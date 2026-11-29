package procurement_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fulfillmentdomain "github.com/dujiao-next/internal/modules/fulfillment/domain"
	orderdomain "github.com/dujiao-next/internal/modules/order/domain"

	mappingdomain "github.com/dujiao-next/internal/modules/catalog/mapping/domain"

	"github.com/dujiao-next/internal/constants"
	procurementcontract "github.com/dujiao-next/internal/modules/procurement/contract"
	siteconnectionapp "github.com/dujiao-next/internal/modules/siteconnection/application"
)

// ── SubmitToUpstream tests ──

func TestSubmitToUpstream_Success(t *testing.T) {
	db := setupProcurementTestDB(t)

	order := createProcTestOrder(t, db, "PROC-SUBMIT-001", constants.OrderStatusPaid, constants.FulfillmentTypeUpstream)
	// 创建 product mapping 和 sku mapping
	pm := &mappingdomain.Mapping{
		ConnectionID:      1,
		LocalProductID:    1,
		UpstreamProductID: 101,
		IsActive:          true,
	}
	db.Create(pm)
	sm := &mappingdomain.SKUMapping{
		ProductMappingID: pm.ID,
		LocalSKUID:       1,
		UpstreamSKUID:    201,
		UpstreamIsActive: true,
	}
	db.Create(sm)

	// mock upstream server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"order_id": 999,
			"order_no": "UP-999",
			"status":   "accepted",
			"amount":   "50.00",
			"currency": "CNY",
		})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, err := connSvc.Create(siteconnectionapp.CreateInput{
		Name:      "test-upstream",
		BaseURL:   server.URL,
		ApiKey:    "key",
		ApiSecret: "secret",
		Protocol:  constants.ConnectionProtocolDujiaoNext,
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}

	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "pending")

	svc := newTestProcurementService(db, connSvc)

	if err := svc.SubmitToUpstream(proc.ID); err != nil {
		t.Fatalf("SubmitToUpstream: %v", err)
	}

	// 验证采购单状态 = accepted
	var updatedProc ProcurementOrder
	db.First(&updatedProc, proc.ID)
	if updatedProc.Status != "accepted" {
		t.Errorf("expected procurement status 'accepted', got %q", updatedProc.Status)
	}
	if updatedProc.UpstreamOrderID != 999 {
		t.Errorf("expected upstream_order_id=999, got %d", updatedProc.UpstreamOrderID)
	}

	// 验证本地订单状态 = fulfilling
	var updatedOrder orderdomain.Order
	db.First(&updatedOrder, order.ID)
	if updatedOrder.Status != constants.OrderStatusFulfilling {
		t.Errorf("expected order status %q, got %q", constants.OrderStatusFulfilling, updatedOrder.Status)
	}
}

func TestSubmitToUpstream_NonRetryableError_Rejects(t *testing.T) {
	db := setupProcurementTestDB(t)

	order := createProcTestOrder(t, db, "PROC-NONRETRY-001", constants.OrderStatusFulfilling, constants.FulfillmentTypeUpstream)
	pm := &mappingdomain.Mapping{ConnectionID: 1, LocalProductID: 1, UpstreamProductID: 101, IsActive: true}
	db.Create(pm)
	sm := &mappingdomain.SKUMapping{ProductMappingID: pm.ID, LocalSKUID: 1, UpstreamSKUID: 201, UpstreamIsActive: true}
	db.Create(sm)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ok":            false,
			"error_code":    "product_out_of_stock",
			"error_message": "product out of stock",
		})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, _ := connSvc.Create(siteconnectionapp.CreateInput{
		Name: "test-upstream", BaseURL: server.URL,
		ApiKey: "key", ApiSecret: "secret", Protocol: constants.ConnectionProtocolDujiaoNext,
	})

	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "pending")
	svc := newTestProcurementService(db, connSvc)

	// 不可重试错误应返回 error
	_ = svc.SubmitToUpstream(proc.ID)

	// 验证采购单状态 = rejected
	var updatedProc ProcurementOrder
	db.First(&updatedProc, proc.ID)
	if updatedProc.Status != "rejected" {
		t.Errorf("expected procurement status 'rejected', got %q", updatedProc.Status)
	}

	// 验证本地订单状态回退到 paid
	var updatedOrder orderdomain.Order
	db.First(&updatedOrder, order.ID)
	if updatedOrder.Status != constants.OrderStatusPaid {
		t.Errorf("expected order status %q after rejection, got %q", constants.OrderStatusPaid, updatedOrder.Status)
	}
}

func TestSubmitToUpstream_RetryableError_Retries(t *testing.T) {
	db := setupProcurementTestDB(t)

	order := createProcTestOrder(t, db, "PROC-RETRY-001", constants.OrderStatusFulfilling, constants.FulfillmentTypeUpstream)
	pm := &mappingdomain.Mapping{ConnectionID: 1, LocalProductID: 1, UpstreamProductID: 101, IsActive: true}
	db.Create(pm)
	sm := &mappingdomain.SKUMapping{ProductMappingID: pm.ID, LocalSKUID: 1, UpstreamSKUID: 201, UpstreamIsActive: true}
	db.Create(sm)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ok":            false,
			"error_code":    "server_error",
			"error_message": "temporary failure",
		})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, _ := connSvc.Create(siteconnectionapp.CreateInput{
		Name: "test-upstream", BaseURL: server.URL,
		ApiKey: "key", ApiSecret: "secret", Protocol: constants.ConnectionProtocolDujiaoNext,
		RetryMax: 3,
	})

	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "pending")
	svc := newTestProcurementService(db, connSvc)

	// 可重试错误不应返回 error（已入队重试）
	if err := svc.SubmitToUpstream(proc.ID); err != nil {
		t.Fatalf("expected no error for retryable failure, got: %v", err)
	}

	// 验证采购单状态 = failed（而非 rejected）
	var updatedProc ProcurementOrder
	db.First(&updatedProc, proc.ID)
	if updatedProc.Status != "failed" {
		t.Errorf("expected procurement status 'failed', got %q", updatedProc.Status)
	}
	if updatedProc.RetryCount != 1 {
		t.Errorf("expected retry_count=1, got %d", updatedProc.RetryCount)
	}
}

func TestHandleSubmitFailure_MaxRetriesExhausted(t *testing.T) {
	db := setupProcurementTestDB(t)

	order := createProcTestOrder(t, db, "PROC-MAXRETRY-001", constants.OrderStatusFulfilling, constants.FulfillmentTypeUpstream)
	productMapping := &mappingdomain.Mapping{ConnectionID: 1, LocalProductID: 1, UpstreamProductID: 101, IsActive: true}
	db.Create(productMapping)
	db.Create(&mappingdomain.SKUMapping{
		ProductMappingID: productMapping.ID,
		LocalSKUID:       1,
		UpstreamSKUID:    201,
		UpstreamIsActive: true,
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":            false,
			"error_code":    "server_error",
			"error_message": "timeout after retries",
		})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, err := connSvc.Create(siteconnectionapp.CreateInput{
		Name: "test-upstream", BaseURL: server.URL,
		ApiKey: "key", ApiSecret: "secret", Protocol: constants.ConnectionProtocolDujiaoNext,
		RetryMax: 2, RetryIntervals: "[30,60]",
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}

	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "failed")
	// 设置 retry_count 已达上限
	db.Model(proc).Update("retry_count", 2)

	svc := newTestProcurementService(db, connSvc)

	// 通过公开提交入口验证：可重试错误在次数耗尽后仍必须转为 rejected。
	_ = svc.SubmitToUpstream(proc.ID)

	// 验证采购单状态 = rejected
	var updatedProc ProcurementOrder
	db.First(&updatedProc, proc.ID)
	if updatedProc.Status != "rejected" {
		t.Errorf("expected procurement status 'rejected', got %q", updatedProc.Status)
	}

	// 验证本地订单回退到 paid
	var updatedOrder orderdomain.Order
	db.First(&updatedOrder, order.ID)
	if updatedOrder.Status != constants.OrderStatusPaid {
		t.Errorf("expected order status %q, got %q", constants.OrderStatusPaid, updatedOrder.Status)
	}
}

func TestCancelManual_AcceptedKeepsStatusWhenUpstreamRefuses(t *testing.T) {
	db := setupProcurementTestDB(t)
	order := createProcTestOrder(t, db, "PROC-CANCEL-001", constants.OrderStatusFulfilling, constants.FulfillmentTypeUpstream)

	// 上游已支付的订单不允许取消
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": "cancel_not_allowed"})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, err := connSvc.Create(siteconnectionapp.CreateInput{
		Name: "test-upstream", BaseURL: server.URL, ApiKey: "key", ApiSecret: "secret",
		Protocol: constants.ConnectionProtocolDujiaoNext,
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, constants.ProcurementStatusAccepted)
	db.Model(proc).Update("upstream_order_id", 999)

	svc := newTestProcurementService(db, connSvc)
	if err := svc.CancelManual(proc.ID); !errors.Is(err, procurementcontract.ErrUpstreamCancelRefused) {
		t.Fatalf("expected ErrUpstreamCancelRefused, got %v", err)
	}
	var reloaded ProcurementOrder
	db.First(&reloaded, proc.ID)
	if reloaded.Status != constants.ProcurementStatusAccepted {
		t.Fatalf("expected procurement to stay accepted, got %q", reloaded.Status)
	}
}

// 上游以非 200 + 错误码拒单（如余额不足）时按错误码判断，不可重试的直接拒绝，不反复打上游。
func TestSubmitToUpstream_HTTPErrorWithNonRetryableCode_Rejects(t *testing.T) {
	db := setupProcurementTestDB(t)
	order := createProcTestOrder(t, db, "PROC-HTTP402-001", constants.OrderStatusFulfilling, constants.FulfillmentTypeUpstream)
	pm := &mappingdomain.Mapping{ConnectionID: 1, LocalProductID: 1, UpstreamProductID: 101, IsActive: true}
	db.Create(pm)
	db.Create(&mappingdomain.SKUMapping{ProductMappingID: pm.ID, LocalSKUID: 1, UpstreamSKUID: 201, UpstreamIsActive: true})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": "insufficient_balance", "error_message": "balance not enough"})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, _ := connSvc.Create(siteconnectionapp.CreateInput{
		Name: "test-upstream", BaseURL: server.URL,
		ApiKey: "key", ApiSecret: "secret", Protocol: constants.ConnectionProtocolDujiaoNext,
	})
	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "pending")
	_ = newTestProcurementService(db, connSvc).SubmitToUpstream(proc.ID)

	var updated ProcurementOrder
	db.First(&updated, proc.ID)
	if updated.Status != constants.ProcurementStatusRejected || updated.RetryCount != 0 {
		t.Fatalf("expected rejected without retries, got status=%q retry_count=%d", updated.Status, updated.RetryCount)
	}
}

// 本地订单已退款时（如巡检补投历史积压单），不能再去上游下单扣款。
func TestSubmitToUpstream_LocalOrderRefunded_RejectsWithoutCallingUpstream(t *testing.T) {
	db := setupProcurementTestDB(t)
	order := createProcTestOrder(t, db, "PROC-REFUNDED-001", constants.OrderStatusRefunded, constants.FulfillmentTypeUpstream)
	pm := &mappingdomain.Mapping{ConnectionID: 1, LocalProductID: 1, UpstreamProductID: 101, IsActive: true}
	db.Create(pm)
	db.Create(&mappingdomain.SKUMapping{ProductMappingID: pm.ID, LocalSKUID: 1, UpstreamSKUID: 201, UpstreamIsActive: true})

	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "order_id": 999, "order_no": "UP-999"})
	}))
	defer server.Close()

	connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, _ := connSvc.Create(siteconnectionapp.CreateInput{
		Name: "test-upstream", BaseURL: server.URL,
		ApiKey: "key", ApiSecret: "secret", Protocol: constants.ConnectionProtocolDujiaoNext,
	})
	proc := createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "failed")
	if err := newTestProcurementService(db, connSvc).SubmitToUpstream(proc.ID); err != nil {
		t.Fatalf("SubmitToUpstream: %v", err)
	}

	var updated ProcurementOrder
	db.First(&updated, proc.ID)
	if called || updated.Status != constants.ProcurementStatusRejected {
		t.Fatalf("expected rejected without upstream call, got called=%v status=%q", called, updated.Status)
	}
}

// 下单响应回来前采购单已被回调推进或被管理员取消：不回退状态，但必须补记上游订单号供对账与退款同步。
func TestSubmitToUpstream_StatusChangedDuringRequest_KeepsStatusAndRecordsUpstreamOrder(t *testing.T) {
	for _, concurrent := range []string{constants.ProcurementStatusFulfilled, constants.ProcurementStatusCanceled} {
		t.Run(concurrent, func(t *testing.T) {
			db := setupProcurementTestDB(t)
			order := createProcTestOrder(t, db, "PROC-RACE-"+concurrent, constants.OrderStatusPaid, constants.FulfillmentTypeUpstream)
			pm := &mappingdomain.Mapping{ConnectionID: 1, LocalProductID: 1, UpstreamProductID: 101, IsActive: true}
			db.Create(pm)
			db.Create(&mappingdomain.SKUMapping{ProductMappingID: pm.ID, LocalSKUID: 1, UpstreamSKUID: 201, UpstreamIsActive: true})

			var procID uint
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				db.Model(&ProcurementOrder{}).Where("id = ?", procID).Update("status", concurrent)
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "order_id": 999, "order_no": "UP-999", "amount": "50.00", "currency": "CNY"})
			}))
			defer server.Close()

			connSvc := newTestSiteConnectionService(db, "test-key", t.TempDir())
			conn, _ := connSvc.Create(siteconnectionapp.CreateInput{
				Name: "test-upstream", BaseURL: server.URL,
				ApiKey: "key", ApiSecret: "secret", Protocol: constants.ConnectionProtocolDujiaoNext,
			})
			procID = createTestProcurementOrder(t, db, conn.ID, order.ID, order.OrderNo, "pending").ID
			if err := newTestProcurementService(db, connSvc).SubmitToUpstream(procID); err != nil {
				t.Fatalf("SubmitToUpstream: %v", err)
			}

			var updated ProcurementOrder
			db.First(&updated, procID)
			if updated.Status != concurrent || updated.UpstreamOrderID != 999 || updated.UpstreamOrderNo != "UP-999" {
				t.Fatalf("expected status=%q with upstream order recorded, got status=%q upstream_order_id=%d no=%q",
					concurrent, updated.Status, updated.UpstreamOrderID, updated.UpstreamOrderNo)
			}
		})
	}
}

func TestCanbosoPurchaseReusesRequestAndRecoversSavedDelivery(t *testing.T) {
	db := setupProcurementTestDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	order := createProcTestOrder(t, db, "CANBOSO-1", constants.OrderStatusPaid, constants.FulfillmentTypeUpstream)

	type request struct {
		TraceID string
		Body    map[string]any
	}
	var mu sync.Mutex
	var requests []request
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/telegram-buyer/purchase" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode purchase: %v", err)
		}
		requests = append(requests, request{TraceID: r.Header.Get("Idempotency-Key"), Body: body})
		switch len(requests) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			w.Header().Set("Retry-After", "95")
			w.WriteHeader(http.StatusTooManyRequests)
		case 3:
			fmt.Fprint(w, `{"success":true,"order":{"orderCode":"CB-123","status":"completed","productId":"original-product","productType":"account","quantity":1},
				"payment":{"amount":1.125,"currency":"USD"},"delivery":{"accounts":[{"user":"mock-account","password":"mock-password","otherInfo":"example"}]}}`)
		default:
			t.Error("unexpected repeat purchase")
			w.WriteHeader(http.StatusConflict)
		}
	}))
	t.Cleanup(server.Close)
	// The production adapter uses the default transport with normal TLS verification.
	previousTransport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = previousTransport })

	connections := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, err := connections.Create(siteconnectionapp.CreateInput{
		Name: "Canboso", BaseURL: server.URL, ApiKey: "mock-buyer-key",
		Protocol: constants.ConnectionProtocolCanboso, RetryIntervals: "[1]",
	})
	if err != nil {
		t.Fatal(err)
	}
	if conn.ApiKey != "" || conn.ApiSecret == "" || conn.ApiSecret == "mock-buyer-key" {
		t.Fatal("Buyer API Key must only be stored as an encrypted secret")
	}
	mapping := &mappingdomain.Mapping{
		ConnectionID: conn.ID, LocalProductID: order.Items[0].ProductID,
		UpstreamProductID: 123, ExternalProductID: "original-product", IsActive: true,
	}
	if err := db.Create(mapping).Error; err != nil {
		t.Fatal(err)
	}

	svc := newTestProcurementService(db, connections)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			err := svc.CreateForOrder(order.ID)
			if err != nil && !errors.Is(err, procurementcontract.ErrExists) {
				t.Errorf("create procurement: %v", err)
			}
		})
	}
	wg.Wait()
	var orders []ProcurementOrder
	if err := db.Where("local_order_id = ?", order.ID).Find(&orders).Error; err != nil || len(orders) != 1 {
		t.Fatalf("expected exactly one procurement order, got %d: %v", len(orders), err)
	}
	purchase := orders[0]
	reload := func() ProcurementOrder {
		t.Helper()
		var current ProcurementOrder
		if err := db.First(&current, purchase.ID).Error; err != nil {
			t.Fatal(err)
		}
		return current
	}
	makeRetryDue := func() {
		t.Helper()
		if err := db.Model(&purchase).Update("next_retry_at", time.Now().Add(-time.Second)).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := svc.SubmitToUpstream(purchase.ID); err != nil {
		t.Fatal(err)
	}
	if first := reload(); first.Status != constants.ProcurementStatusFailed || first.PurchaseStartedAt == nil {
		t.Fatalf("ambiguous first response did not preserve the purchase attempt: %+v", first)
	}

	if err := db.Model(mapping).Update("external_product_id", "edited-product").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&order.Items[0]).Update("quantity", 7).Error; err != nil {
		t.Fatal(err)
	}
	makeRetryDue()
	before := time.Now()
	if err := svc.SubmitToUpstream(purchase.ID); err != nil {
		t.Fatal(err)
	}
	if limited := reload(); limited.NextRetryAt == nil || limited.NextRetryAt.Before(before.Add(95*time.Second)) {
		t.Fatalf("purchase did not honor Retry-After: %v", limited.NextRetryAt)
	}
	if err := svc.SubmitToUpstream(purchase.ID); err != nil {
		t.Fatal(err)
	}

	// Force the first local delivery to fail after the upstream result was saved.
	if err := db.Exec(`CREATE TRIGGER fail_procurement_delivery BEFORE INSERT ON fulfillments
		BEGIN SELECT RAISE(FAIL, 'simulated delivery failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	makeRetryDue()
	if err := svc.SubmitToUpstream(purchase.ID); err == nil {
		t.Fatal("expected the initial delivery to fail")
	}
	accepted := reload()
	if accepted.Status != constants.ProcurementStatusAccepted || accepted.UpstreamOrderNo != "CB-123" ||
		accepted.UpstreamAmountExact != "1.125" || accepted.UpstreamCurrency != "USD" || accepted.UpstreamPayload == "" {
		t.Fatalf("purchase result was not durably saved before delivery: %+v", accepted)
	}
	if err := db.Exec("DROP TRIGGER fail_procurement_delivery").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := svc.PollUpstreamStatus(purchase.ID); err != nil {
			t.Fatal(err)
		}
	}
	var deliveries []fulfillmentdomain.Fulfillment
	if err := db.Where("order_id = ?", order.ID).Find(&deliveries).Error; err != nil || len(deliveries) != 1 {
		t.Fatalf("expected exactly one fulfillment, got %d: %v", len(deliveries), err)
	}
	if deliveries[0].Payload != accepted.UpstreamPayload || reload().Status != constants.ProcurementStatusFulfilled {
		t.Fatal("recovery did not deliver the saved account")
	}
	var delivered orderdomain.Order
	if err := db.First(&delivered, order.ID).Error; err != nil || delivered.Status != constants.OrderStatusDelivered {
		t.Fatalf("local order was not marked delivered: %s, %v", delivered.Status, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("expected three attempts and no purchase during recovery, got %d", len(requests))
	}
	for _, req := range requests {
		if req.TraceID == "" || req.TraceID != purchase.TraceID || req.Body["key"] != "mock-buyer-key" ||
			req.Body["product_id"] != "original-product" || req.Body["quantity"] != float64(1) {
			t.Fatal("purchase replay changed its idempotency key or frozen request parameters")
		}
	}
}

func TestAltivoxPurchaseDoesNotReplayAndCanFulfillByOrderCode(t *testing.T) {
	db := setupProcurementTestDB(t)
	var posts atomic.Int32
	var lookups atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Source-Api-Key") != "test-altivox-key" {
			t.Error("source key missing")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/internal-source/v1/orders":
			posts.Add(1)
			var body struct {
				ClientOrderCode string `json:"clientOrderCode"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode order: %v", err)
			}
			switch body.ClientOrderCode {
			case "ALTIVOX-AMBIGUOUS":
				w.WriteHeader(http.StatusServiceUnavailable)
			case "ALTIVOX-ACCEPTED":
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, `{"success":true,"orderCode":"SRC-ACCEPTED"}`)
			default:
				t.Errorf("unexpected order reference %q", body.ClientOrderCode)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "GET /api/v1/internal-source/v1/orders/SRC-ACCEPTED":
			lookups.Add(1)
			fmt.Fprint(w, `{"orderCode":"SRC-ACCEPTED","status":"completed","deliveredText":"mock delivery"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	previousTransport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = previousTransport })

	connections := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, err := connections.Create(siteconnectionapp.CreateInput{
		Name: "AltivoxAI", BaseURL: server.URL, ApiKey: "test-altivox-key",
		Protocol: constants.ConnectionProtocolAltivoxAI,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conn.ApiKey != "" || conn.ApiSecret == "" || conn.ApiSecret == "test-altivox-key" {
		t.Fatal("Source API Key must only be stored as an encrypted secret")
	}

	svc := newTestProcurementService(db, connections)
	create := func(reference string) ProcurementOrder {
		t.Helper()
		order := createProcTestOrder(t, db, reference, constants.OrderStatusPaid, constants.FulfillmentTypeUpstream)
		var mapping mappingdomain.Mapping
		if err := db.Where("local_product_id = ?", order.Items[0].ProductID).FirstOrCreate(&mapping, mappingdomain.Mapping{
			ConnectionID: conn.ID, LocalProductID: order.Items[0].ProductID,
			UpstreamProductID: 123, ExternalProductID: "product-a", IsActive: true,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.CreateForOrder(order.ID); err != nil {
			t.Fatal(err)
		}
		var purchase ProcurementOrder
		if err := db.Where("local_order_id = ?", order.ID).First(&purchase).Error; err != nil {
			t.Fatal(err)
		}
		return purchase
	}
	ambiguous := create("ALTIVOX-AMBIGUOUS")
	if err := svc.SubmitToUpstream(ambiguous.ID); err == nil {
		t.Fatal("expected the uncertain purchase to be rejected")
	}
	if err := db.First(&ambiguous, ambiguous.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ambiguous.Status != constants.ProcurementStatusRejected || ambiguous.PurchaseStartedAt == nil || ambiguous.NextRetryAt != nil {
		t.Fatalf("uncertain purchase lost its review state: %+v", ambiguous)
	}
	if err := svc.SubmitToUpstream(ambiguous.ID); !errors.Is(err, procurementcontract.ErrStatusInvalid) {
		t.Fatalf("repeat submit: %v", err)
	}
	if err := svc.RetryManual(ambiguous.ID); !errors.Is(err, procurementcontract.ErrStatusInvalid) {
		t.Fatalf("manual retry: %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("uncertain purchase submitted %d times", posts.Load())
	}

	accepted := create("ALTIVOX-ACCEPTED")
	if err := svc.SubmitToUpstream(accepted.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := svc.PollUpstreamStatus(accepted.ID); err != nil {
			t.Fatal(err)
		}
	}
	var deliveries []fulfillmentdomain.Fulfillment
	if err := db.Where("order_id = ?", accepted.LocalOrderID).Find(&deliveries).Error; err != nil {
		t.Fatal(err)
	}
	if len(deliveries) != 1 || deliveries[0].Payload != "mock delivery" || posts.Load() != 2 || lookups.Load() != 1 {
		t.Fatalf("expected a single delivery from lookup, got deliveries=%d posts=%d lookups=%d", len(deliveries), posts.Load(), lookups.Load())
	}
}

func TestQwanHaiRetainsDeliveryAndDoesNotReplayUncertainPurchase(t *testing.T) {
	db := setupProcurementTestDB(t)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/telehub/buy" || r.Header.Get("X-API-KEY") != "qwanhai-test-key" {
			t.Error("unexpected QwanHai request")
			http.NotFound(w, r)
			return
		}
		switch requests.Add(1) {
		case 1:
			fmt.Fprint(w, `{"success":true,"data":{"order_id":109,"total_amount":8000,"accounts":["mock delivery"],
				"items":[{"sku":"QH1-1","account":"mock delivery"}]}}`)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Error("QwanHai purchase was repeated")
			w.WriteHeader(http.StatusConflict)
		}
	}))
	t.Cleanup(server.Close)
	previousTransport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	connections := newTestSiteConnectionService(db, "test-key", t.TempDir())
	conn, err := connections.Create(siteconnectionapp.CreateInput{
		Name: "QwanHai", BaseURL: server.URL, ApiKey: "qwanhai-test-key", Protocol: constants.ConnectionProtocolQwanHai,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conn.ApiKey != "" || conn.ApiSecret == "" || conn.ApiSecret == "qwanhai-test-key" {
		t.Fatal("QwanHai API key must be encrypted")
	}
	svc := newTestProcurementService(db, connections)
	newPurchase := func(orderNo string) ProcurementOrder {
		t.Helper()
		order := createProcTestOrder(t, db, orderNo, constants.OrderStatusPaid, constants.FulfillmentTypeUpstream)
		var mapping mappingdomain.Mapping
		if err := db.Where("local_product_id = ?", order.Items[0].ProductID).FirstOrCreate(&mapping, mappingdomain.Mapping{
			ConnectionID: conn.ID, LocalProductID: order.Items[0].ProductID,
			UpstreamProductID: 7, ExternalProductID: "7", IsActive: true,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.CreateForOrder(order.ID); err != nil {
			t.Fatal(err)
		}
		var purchase ProcurementOrder
		if err := db.Where("local_order_id = ?", order.ID).First(&purchase).Error; err != nil {
			t.Fatal(err)
		}
		return purchase
	}
	first := newPurchase("QWANHAI-DELIVERED")
	if err := svc.SubmitToUpstream(first.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&first, first.ID).Error; err != nil {
		t.Fatal(err)
	}
	if first.Status != constants.ProcurementStatusFulfilled || first.UpstreamOrderID != 109 || first.UpstreamOrderNo != "109" ||
		first.UpstreamAmountExact != "8000" || first.UpstreamCurrency != "VND" || first.UpstreamPayload != "mock delivery | SKU: QH1-1" {
		t.Fatalf("QwanHai purchase details were not persisted: %+v", first)
	}

	uncertain := newPurchase("QWANHAI-UNCERTAIN")
	if err := svc.SubmitToUpstream(uncertain.ID); err == nil {
		t.Fatal("expected uncertain purchase to require review")
	}
	if err := db.First(&uncertain, uncertain.ID).Error; err != nil {
		t.Fatal(err)
	}
	if uncertain.Status != constants.ProcurementStatusRejected || uncertain.PurchaseStartedAt == nil || uncertain.NextRetryAt != nil {
		t.Fatalf("uncertain purchase claim was not retained: %+v", uncertain)
	}
	if err := svc.RetryManual(uncertain.ID); !errors.Is(err, procurementcontract.ErrStatusInvalid) {
		t.Fatalf("uncertain purchase was retryable: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("expected two independent purchases, got %d", requests.Load())
	}
}
