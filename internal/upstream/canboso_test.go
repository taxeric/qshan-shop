package upstream

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	siteconnectiondomain "github.com/dujiao-next/internal/modules/siteconnection/domain"
)

func TestCanbosoCatalogBalanceAndOrderHistory(t *testing.T) {
	var productRequests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case canbosoAPIPath + "balance":
			if r.URL.Query().Get("key") != "test-buyer-key" {
				t.Error("balance did not authenticate with its documented query parameter")
			}
			fmt.Fprint(w, `{"success":true,"balance":18.259259,"walletCurrency":"USD"}`)
		case canbosoAPIPath + "products":
			productRequests.Add(1)
			if r.URL.Query().Get("key") != "test-buyer-key" {
				t.Error("catalog did not authenticate with its documented query parameter")
			}
			fmt.Fprint(w, `{"success":true,"walletCurrency":"USD","products":[
				{"productId":"Alpha-1","productType":"account","name":"First account","price":{"amount":1.125,"currency":"USD"},"availability":{"available":3}},
				{"productId":"Beta-2","productType":"account","name":"Second account","price":{"amount":2,"currency":"USD"},"availability":{"available":null}},
				{"productId":"slot_chatgpt_business","productType":"slot"}
			]}`)
		case canbosoAPIPath + "orders":
			if r.Header.Get("x-buyer-key") != "test-buyer-key" || r.URL.Query().Get("orderCode") != "ORDER-test" || r.URL.Query().Has("key") {
				t.Error("order lookup did not use header authentication and an exact order code")
			}
			fmt.Fprint(w, `{"success":true,"orders":[{"orderCode":"ORDER-TEST","status":"completed","payment":{"amountUsd":1.125,"amountVnd":null}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	adapter, err := newCanbosoAdapter(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiSecret: "test-buyer-key"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = server.Client().Transport
	ctx := context.Background()

	ping, err := adapter.Ping(ctx)
	if err != nil || ping.Balance != "18.259259" || ping.Currency != "USD" {
		t.Fatalf("unexpected balance: %+v, %v", ping, err)
	}
	first, err := adapter.ListProducts(ctx, ListProductsOpts{Page: 1, PageSize: 1})
	if err != nil || first.Total != 2 || !first.FullSnapshot || len(first.Items) != 1 {
		t.Fatalf("unexpected catalog page: %+v, %v", first, err)
	}
	product := first.Items[0]
	if product.ExternalProductID != "Alpha-1" || product.ID == 0 || uint64(product.ID) >= 1<<53 ||
		len(product.SKUs) != 1 || product.SKUs[0].StockQuantity != 3 || product.PriceAmount != "1.125" {
		t.Fatalf("incorrectly mapped account product: %+v", product)
	}
	second, err := adapter.ListProducts(ctx, ListProductsOpts{Page: 2, PageSize: 1})
	if err != nil || len(second.Items) != 1 || second.Items[0].SKUs[0].StockQuantity != 0 || productRequests.Load() != 1 {
		t.Fatalf("catalog pages did not reuse the same snapshot: %+v, %v", second, err)
	}
	detail, err := adapter.GetOrderByCode(ctx, "ORDER-test", "USD")
	if err != nil || detail.Status != "completed" || detail.Amount != "1.125" || detail.Fulfillment != nil {
		t.Fatalf("unexpected order history response: %+v, %v", detail, err)
	}
}

func TestCanbosoDoesNotLogBuyerKeyOrFollowRedirect(t *testing.T) {
	var redirected atomic.Bool
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
	}))
	t.Cleanup(destination.Close)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	adapter, err := newCanbosoAdapter(&siteconnectiondomain.Connection{BaseURL: server.URL, ApiSecret: "test-buyer-key"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = server.Client().Transport
	_, err = adapter.Ping(context.Background())
	if err == nil || strings.Contains(err.Error(), "test-buyer-key") || redirected.Load() {
		t.Fatalf("unexpected redirect result: %v", err)
	}
	server.Close()
	_, err = adapter.Ping(context.Background())
	if err == nil || strings.Contains(err.Error(), "test-buyer-key") {
		t.Fatalf("transport error exposed credentials: %v", err)
	}
}

func TestCanbosoSharesCatalogAcrossImportBatchesAndHonorsCooldown(t *testing.T) {
	var requests atomic.Int32
	var limited atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if limited.Load() {
			w.Header().Set("Retry-After", "75")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"success":true,"walletCurrency":"USD","products":[
			{"productId":"p1","name":"Account","productType":"account","price":{"amount":5,"currency":"USD"},"availability":{"available":3}}
		]}`)
	}))
	t.Cleanup(server.Close)
	newAdapter := func() *CanbosoAdapter {
		t.Helper()
		adapter, err := newCanbosoAdapter(&siteconnectiondomain.Connection{
			BaseURL: server.URL, ApiSecret: "batch-test-key",
		}, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		adapter.client.Transport = server.Client().Transport
		return adapter
	}
	ctx := context.Background()
	opts := ListProductsOpts{ReuseSnapshot: true}
	for range 5 {
		result, err := newAdapter().ListProducts(ctx, opts)
		if err != nil || len(result.Items) != 1 {
			t.Fatalf("unexpected catalog: %+v, %v", result, err)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("expected one upstream request across five batches, got %d", requests.Load())
	}
	id := canbosoCatalogID("p1")
	if _, err := newAdapter().GetProduct(ctx, id); err != nil || requests.Load() != 2 {
		t.Fatalf("stock refresh did not request a fresh catalog: %v", err)
	}
	limited.Store(true)
	if _, err := newAdapter().GetProduct(ctx, id); CanbosoCatalogRetryAfter(err) != 75*time.Second {
		t.Fatalf("expected upstream cooldown, got %v", err)
	}
	if _, err := newAdapter().ListProducts(ctx, opts); CanbosoCatalogRetryAfter(err) < 74*time.Second {
		t.Fatalf("expected subsequent imports to honor cooldown, got %v", err)
	}
	if requests.Load() != 3 {
		t.Fatalf("expected no upstream calls during cooldown, got %d total", requests.Load())
	}
}
