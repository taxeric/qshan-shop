package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	siteconnectiondomain "github.com/dujiao-next/internal/modules/siteconnection/domain"
)

func TestQwanHaiReadsVNDBalanceAndCatalog(t *testing.T) {
	const key = "test-qwanhai-key"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-API-KEY") != key || r.URL.RawQuery != "" {
			t.Error("catalog and wallet require the API key header")
		}
		switch r.URL.Path {
		case qwanHaiAPIPath + "user":
			fmt.Fprint(w, `{"success":true,"data":{"balance":125000.5,"balance_usdt":100,"telegram_id":5001485040}}`)
		case qwanHaiAPIPath + "products":
			fmt.Fprint(w, `{"success":true,"data":[
				{"id":7,"name":"Item A","price_vnd":8000,"price":10000,"price_usdt":0.4,"stock":2},
				{"id":8,"name":"Item B","price":12000,"stock":0}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	adapter, err := newQwanHaiAdapter(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiSecret: key})
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = server.Client().Transport
	ctx := context.Background()
	wallet, err := adapter.Ping(ctx)
	if err != nil || wallet.Currency != "VND" || wallet.Balance != "125000.5" || wallet.UserID != 0 {
		t.Fatalf("unexpected wallet: %+v, %v", wallet, err)
	}
	first, err := adapter.ListProducts(ctx, ListProductsOpts{Page: 1, PageSize: 1})
	if err != nil || !first.FullSnapshot || first.Total != 2 || len(first.Items) != 1 {
		t.Fatalf("unexpected first page: %+v, %v", first, err)
	}
	product := first.Items[0]
	if product.ID != 7 || product.ExternalProductID != "7" || product.Currency != "VND" || product.PriceAmount != "8000" || product.SKUs[0].StockQuantity != 2 {
		t.Fatalf("wrong catalog fields: %+v", product)
	}
	second, err := adapter.ListProducts(ctx, ListProductsOpts{Page: 2, PageSize: 1})
	if err != nil || len(second.Items) != 1 || second.Items[0].PriceAmount != "12000" || second.Items[0].SKUs[0].StockQuantity != 0 {
		t.Fatalf("unexpected second page: %+v, %v", second, err)
	}
	if _, err := adapter.GetProduct(ctx, 9); !errors.Is(err, ErrUpstreamProductUnavailable) {
		t.Fatalf("expected absent product to be unavailable, got %v", err)
	}
}

func TestQwanHaiPurchase(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		payload string
		code    string
		wantErr bool
	}{
		{"delivered", 200, `{"success":true,"data":{"order_id":109,"currency":"VND","total_amount":20000,"quantity":2,
			"accounts":["item 1","item 2"],"items":[{"sku":"QH1-1","account":"item 1"},{"sku":"QH1-2","account":"item 2"}]}}`,
			"item 1 | SKU: QH1-1\nitem 2 | SKU: QH1-2", "", false},
		{"legacy response", 200, `{"success":true,"data":{"order_id":109,"total_amount":20000,"accounts":["item 1","item 2"]}}`,
			"item 1\nitem 2", "", false},
		{"partial delivery", 200, `{"success":true,"data":{"order_id":109,"total_amount":20000,"accounts":["item 1"]}}`, "", "", false},
		{"incorrect currency", 200, `{"success":true,"data":{"order_id":109,"currency":"USDT","total_amount":20000,"accounts":["item 1","item 2"]}}`, "", "", false},
		{"conflicting item references", 200, `{"success":true,"data":{"order_id":109,"total_amount":20000,"accounts":["item 1","item 2"],
			"items":[{"sku":"QH1-1","account":"item 2"},{"sku":"QH1-2","account":"item 1"}]}}`, "", "", false},
		{"sold concurrently", 409, `{"success":false}`, "", "product_out_of_stock", false},
		{"ambiguous server error", 500, `{"message":"test-qwanhai-key"}`, "", "", true},
		{"unconfirmed", 200, `{"success":false}`, "", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			const key = "test-qwanhai-key"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != qwanHaiAPIPath+"buy" || r.Header.Get("X-API-KEY") != key || r.Header.Get("Idempotency-Key") != "" {
					t.Error("unexpected purchase request")
				}
				var sent struct {
					ProductID uint   `json:"product_id"`
					Quantity  int    `json:"quantity"`
					Currency  string `json:"currency"`
				}
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || sent.ProductID != 7 || sent.Quantity != 2 || sent.Currency != "vnd" {
					t.Errorf("unexpected purchase parameters: %+v, %v", sent, err)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(server.Close)
			adapter, err := newQwanHaiAdapter(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiSecret: key})
			if err != nil {
				t.Fatal(err)
			}
			adapter.client.Transport = server.Client().Transport
			ctx := context.Background()
			order, err := adapter.CreateOrder(ctx, CreateUpstreamOrderReq{ExternalProductID: "7", Quantity: 2})
			if tc.wantErr {
				if err == nil || strings.Contains(err.Error(), key) {
					t.Fatalf("missing or unsafe error: %v", err)
				}
				return
			}
			if err != nil || order.ErrorCode != tc.code {
				t.Fatalf("unexpected purchase result: %+v, %v", order, err)
			}
			if tc.code != "" {
				if order.OK {
					t.Fatal("definitive rejection must not be accepted")
				}
				return
			}
			if !order.OK || order.OrderID != 109 || order.OrderNo != "109" {
				t.Fatalf("purchase reference was not retained: %+v", order)
			}
			if tc.payload != "" {
				if order.Amount != "20000" || order.Currency != "VND" || order.Fulfillment == nil || order.Fulfillment.Payload != tc.payload {
					t.Fatalf("unexpected fulfillment: %+v, %+v", order, order.Fulfillment)
				}
			} else if order.Fulfillment != nil {
				t.Fatal("invalid purchase must not be automatically delivered")
			}
			if _, err := adapter.GetOrder(ctx, 109); !errors.Is(err, ErrUpstreamOrderLookupNotSupported) {
				t.Fatalf("unexpected QwanHai lookup: %v", err)
			}
		})
	}
}
