package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dujiao-next/internal/modules/catalog/product/manualform"
	siteconnectiondomain "github.com/dujiao-next/internal/modules/siteconnection/domain"
	"github.com/dujiao-next/internal/shared/jsonmap"
)

func TestAltivoxCatalogBalanceAndOrder(t *testing.T) {
	ctx := context.Background()
	const key = "test-source-key"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Source-Api-Key"); got != key {
			t.Errorf("wrong source key: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + altivoxAPIPrefix + "balance":
			fmt.Fprint(w, `{"success":true,"balance":300000,"currency":"VND","connectionId":"test-profile"}`)
		case "GET " + altivoxAPIPrefix + "catalog":
			fmt.Fprint(w, `{"success":true,"products":[{"id":"product-a","name":"Product A","price":20000,"available":4,"requiresCustomerEmail":true}]}`)
		case "POST " + altivoxAPIPrefix + "orders":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode purchase: %v", err)
			}
			if body["productId"] != "product-a" || body["quantity"] != float64(2) ||
				body["clientOrderCode"] != "LOCAL-1" || body["customerEmail"] != "a@example.com\nb@example.com" ||
				len(body) != 4 || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("unexpected request: %v", body)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"success":true,"deliveredText":"delivery\nsecond line","orderCode":"SRC-20260427-ABCD"}`)
		case "GET " + altivoxAPIPrefix + "orders/SRC-20260427-ABCD":
			fmt.Fprint(w, `{"success":true,"data":{"status":"completed","deliveredAccountText":"delivery","totalPriceVnd":40000}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	conn := &siteconnectiondomain.Connection{BaseURL: server.URL + "/api/v1", ApiSecret: key}
	adapter, err := newAltivoxAdapter(conn, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = server.Client().Transport

	balance, err := adapter.Ping(ctx)
	if err != nil || balance.Balance != "300000" || balance.Currency != "VND" {
		t.Fatalf("balance = %+v, err = %v", balance, err)
	}
	catalog, err := adapter.ListProducts(ctx, ListProductsOpts{Page: 1, PageSize: 1})
	if err != nil || catalog.Total != 1 || !catalog.FullSnapshot || len(catalog.Items) != 1 {
		t.Fatalf("catalog = %+v, err = %v", catalog, err)
	}
	product := catalog.Items[0]
	if product.ExternalProductID != "product-a" || product.Currency != "VND" || product.PriceAmount != "20000" ||
		len(product.SKUs) != 1 || product.SKUs[0].StockQuantity != 4 {
		t.Fatalf("product = %+v", product)
	}
	if _, err := adapter.GetProduct(ctx, product.ID+1); !errors.Is(err, ErrUpstreamProductOutOfStock) {
		t.Fatalf("missing catalog product = %v", err)
	}

	input := jsonmap.JSON{"customer_email": " a@example.com\r\n b@example.com "}
	if _, _, err := manualform.ValidateAndNormalizeForQuantity(product.ManualFormSchema, input, 1); !errors.Is(err, manualform.ErrFieldInvalid) {
		t.Fatalf("expected checkout to reject quantity mismatch, got %v", err)
	}
	_, input, err = manualform.ValidateAndNormalizeForQuantity(product.ManualFormSchema, input, 2)
	if err != nil {
		t.Fatal(err)
	}
	result, err := adapter.CreateOrder(ctx, CreateUpstreamOrderReq{
		ExternalProductID: product.ExternalProductID, Quantity: 2, DownstreamOrderNo: "LOCAL-1", ManualFormData: input,
	})
	if err != nil || !result.OK || result.Fulfillment == nil || result.Fulfillment.Payload != "delivery\nsecond line" ||
		result.OrderNo != "SRC-20260427-ABCD" || result.Amount != "" {
		t.Fatalf("purchase result = %+v, err = %v", result, err)
	}
	detail, err := adapter.GetOrderByCode(ctx, result.OrderNo, "")
	if err != nil || detail.Amount != "40000" || detail.Currency != "VND" ||
		detail.Fulfillment == nil || detail.Fulfillment.Payload != "delivery" {
		t.Fatalf("order detail = %+v, err = %v", detail, err)
	}
}

func TestAltivoxPurchaseRefundAndRedirect(t *testing.T) {
	const key = "test-private-source-key"
	var redirected atomic.Bool
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
	}))
	t.Cleanup(redirectTarget.Close)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"success":false,"refunded":true,"message":"out of stock"}`)
			return
		}
		http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)

	adapter, err := newAltivoxAdapter(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiSecret: key}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = server.Client().Transport
	result, err := adapter.CreateOrder(context.Background(), CreateUpstreamOrderReq{
		ExternalProductID: "product-a", Quantity: 1, DownstreamOrderNo: "LOCAL-1",
	})
	if err != nil || result.OK || result.ErrorCode != "product_out_of_stock" {
		t.Fatalf("purchase refund = %+v, err = %v", result, err)
	}
	_, err = adapter.Ping(context.Background())
	if err == nil || strings.Contains(err.Error(), key) || redirected.Load() {
		t.Fatalf("unsafe redirect result: redirected=%v err=%v", redirected.Load(), err)
	}
}
