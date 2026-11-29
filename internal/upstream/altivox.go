package upstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/modules/catalog/product/manualform"
	siteconnectiondomain "github.com/dujiao-next/internal/modules/siteconnection/domain"
	"github.com/dujiao-next/internal/shared/jsonmap"
	"github.com/shopspring/decimal"
)

const (
	altivoxAPIPrefix    = "/api/v1/internal-source/v1/"
	altivoxPayloadLimit = 16 << 20
)

type AltivoxAdapter struct {
	baseURL   string
	sourceKey string
	client    *http.Client
	images    *DujiaoNextAdapter
	catalog   []UpstreamProduct
}

func ValidAltivoxBaseURL(baseURL string) bool {
	return ValidCanbosoBaseURL(strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/api/v1"))
}

func newAltivoxAdapter(conn *siteconnectiondomain.Connection, uploadsDir string) (*AltivoxAdapter, error) {
	if !ValidAltivoxBaseURL(conn.BaseURL) || strings.TrimSpace(conn.ApiSecret) == "" {
		return nil, errors.New("invalid AltivoxAI connection")
	}
	baseURL := strings.TrimSuffix(strings.TrimRight(conn.BaseURL, "/"), "/api/v1")
	imageConn := *conn
	imageConn.BaseURL = baseURL
	return &AltivoxAdapter{
		baseURL: baseURL, sourceKey: conn.ApiSecret, images: NewDujiaoNextAdapter(&imageConn, uploadsDir),
		client: &http.Client{
			Timeout:       25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (a *AltivoxAdapter) PurchaseIdentity() string {
	sum := sha256.Sum256([]byte(a.baseURL + "\x00" + a.sourceKey))
	return hex.EncodeToString(sum[:])
}

type altivoxHTTPError struct{ status int }

func (e *altivoxHTTPError) Error() string { return fmt.Sprintf("AltivoxAI returned HTTP %d", e.status) }

func (a *AltivoxAdapter) request(ctx context.Context, method, endpoint string, body any, target any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return errors.New("invalid AltivoxAI request payload")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+altivoxAPIPrefix+endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid AltivoxAI request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Source-Api-Key", a.sourceKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return errors.New("AltivoxAI request did not complete")
	}
	defer resp.Body.Close()
	if endpoint == "catalog" && resp.StatusCode == http.StatusTooManyRequests {
		delay := retryAfterDuration(resp.Header.Get("Retry-After"), 0)
		if delay <= 0 {
			delay = 30 * time.Second
		}
		return &catalogRateLimitError{after: delay}
	}
	if resp.StatusCode != http.StatusOK && !(method == http.MethodPost && resp.StatusCode == http.StatusCreated) {
		return &altivoxHTTPError{status: resp.StatusCode}
	}
	payload, err = io.ReadAll(io.LimitReader(resp.Body, altivoxPayloadLimit+1))
	if err != nil || len(payload) > altivoxPayloadLimit {
		return errors.New("invalid AltivoxAI response")
	}
	var envelope struct {
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(payload, &envelope) != nil {
		return errors.New("invalid AltivoxAI response")
	}
	if json.Unmarshal(payload, target) != nil {
		return errors.New("invalid AltivoxAI response data")
	}
	if len(envelope.Data) != 0 && (envelope.Success == nil || *envelope.Success) && json.Unmarshal(envelope.Data, target) != nil {
		return errors.New("invalid AltivoxAI response data")
	}
	return nil
}

type altivoxMoney struct {
	Amount   *decimal.Decimal `json:"amount"`
	Currency string           `json:"currency"`
}

func (m *altivoxMoney) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '{' {
		type moneyFields altivoxMoney
		return json.Unmarshal(data, (*moneyFields)(m))
	}
	return json.Unmarshal(data, &m.Amount)
}

func altivoxFirstAmount(amounts ...*decimal.Decimal) *decimal.Decimal {
	for _, amount := range amounts {
		if amount != nil {
			return amount
		}
	}
	return nil
}

func altivoxCurrency(values ...string) string {
	for _, value := range values {
		if code := strings.ToUpper(strings.TrimSpace(value)); code != "" {
			return code
		}
	}
	return "VND"
}

func (a *AltivoxAdapter) Ping(ctx context.Context) (*PingResult, error) {
	var result struct {
		Success  bool             `json:"success"`
		Balance  *decimal.Decimal `json:"balance"`
		Currency string           `json:"currency"`
	}
	if err := a.request(ctx, http.MethodGet, "balance", nil, &result); err != nil {
		return nil, err
	}
	currency := strings.ToUpper(strings.TrimSpace(result.Currency))
	if !result.Success || result.Balance == nil || currency == "" {
		return nil, errors.New("AltivoxAI balance response is incomplete")
	}
	return &PingResult{SiteName: "AltivoxAI", ProtocolVersion: "v1", Balance: result.Balance.String(), Currency: currency}, nil
}

type altivoxProduct struct {
	ID                    string           `json:"id"`
	Name                  string           `json:"name"`
	Description           string           `json:"description"`
	Price                 *decimal.Decimal `json:"price"`
	Available             *int             `json:"available"`
	RequiresCustomerEmail bool             `json:"requiresCustomerEmail"`
}

func (a *AltivoxAdapter) fetchProducts(ctx context.Context) ([]UpstreamProduct, error) {
	var result struct {
		Success  bool             `json:"success"`
		Products []altivoxProduct `json:"products"`
	}
	if err := a.request(ctx, http.MethodGet, "catalog", nil, &result); err != nil {
		return nil, err
	}
	if !result.Success || result.Products == nil {
		return nil, errors.New("AltivoxAI response has no product catalog")
	}
	products := make([]UpstreamProduct, 0, len(result.Products))
	seen := make(map[uint]bool, len(result.Products))
	for _, item := range result.Products {
		id, name := strings.TrimSpace(item.ID), strings.TrimSpace(item.Name)
		amount := item.Price
		if id == "" || name == "" || amount == nil || amount.IsNegative() || item.Available == nil {
			return nil, errors.New("AltivoxAI catalog contains a product with incomplete identity, pricing or stock")
		}
		if amount.IsZero() {
			continue
		}
		catalogID := externalCatalogID(id)
		if seen[catalogID] {
			return nil, errors.New("duplicate AltivoxAI product identifier")
		}
		seen[catalogID] = true
		stock := max(*item.Available, 0)
		stockStatus := constants.ProductStockStatusOutOfStock
		if stock > 0 {
			stockStatus = constants.ProductStockStatusInStock
		}
		product := UpstreamProduct{
			ID: catalogID, ExternalProductID: id, Slug: fmt.Sprintf("altivoxai-%d", catalogID),
			Title: catalogText(name), Description: catalogText(item.Description),
			Currency: "VND", PriceAmount: amount.String(), IsActive: true,
			FulfillmentType: constants.FulfillmentTypeAuto,
			SKUs: []UpstreamSKU{{ID: catalogID, SKUCode: "DEFAULT", PriceAmount: amount.String(), StockQuantity: stock,
				StockStatus: stockStatus, IsActive: true}},
		}
		if item.RequiresCustomerEmail {
			product.ManualFormSchema = jsonmap.JSON{"fields": []any{map[string]any{
				"key": "customer_email", "type": "textarea", "required": true, "email_per_unit": true,
				"label": map[string]any{"zh-CN": "客户邮箱（每件一行）", "zh-TW": "客戶電子郵件（每件一行）", "en-US": "Customer emails (one per item)"},
			}}}
		}
		products = append(products, product)
	}
	return products, nil
}

func (a *AltivoxAdapter) ListCategories(context.Context) (*CategoryListResult, error) {
	return &CategoryListResult{Categories: []UpstreamCategory{}}, nil
}

func (a *AltivoxAdapter) ListProducts(ctx context.Context, opts ListProductsOpts) (*ProductListResult, error) {
	page, pageSize := max(1, opts.Page), opts.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if page == 1 || a.catalog == nil {
		items, err := loadCatalogSnapshot(ctx, "altivoxai:"+a.PurchaseIdentity(), opts.ReuseSnapshot, a.fetchProducts)
		if err != nil {
			return nil, err
		}
		a.catalog = items
	}
	return paginateCatalog(a.catalog, page, pageSize), nil
}

func (a *AltivoxAdapter) GetProduct(ctx context.Context, id uint) (*UpstreamProduct, error) {
	items, err := loadCatalogSnapshot(ctx, "altivoxai:"+a.PurchaseIdentity(), false, a.fetchProducts)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID == id {
			return &item, nil
		}
	}
	return nil, ErrUpstreamProductOutOfStock
}

func (a *AltivoxAdapter) DownloadImage(ctx context.Context, url string) (string, error) {
	return a.images.DownloadImage(ctx, url)
}

type altivoxOrder struct {
	Success              *bool            `json:"success"`
	Refunded             bool             `json:"refunded"`
	Code                 string           `json:"orderCode"`
	Status               string           `json:"status"`
	DeliveredText        string           `json:"deliveredText"`
	DeliveredAccountText string           `json:"deliveredAccountText"`
	Amount               altivoxMoney     `json:"amount"`
	TotalAmount          altivoxMoney     `json:"totalAmount"`
	TotalPriceVND        *decimal.Decimal `json:"totalPriceVnd"`
	Currency             string           `json:"currency"`
}

func (o altivoxOrder) payment(fallbackCurrency string) (amount, currency string) {
	if o.TotalPriceVND != nil {
		return o.TotalPriceVND.String(), "VND"
	}
	currency = altivoxCurrency(o.Amount.Currency, o.TotalAmount.Currency, o.Currency, fallbackCurrency)
	if value := altivoxFirstAmount(o.Amount.Amount, o.TotalAmount.Amount); value != nil && !value.IsNegative() {
		amount = value.String()
	}
	return amount, currency
}

func (o altivoxOrder) fulfillment() *UpstreamFulfillment {
	payload := o.DeliveredText
	if strings.TrimSpace(payload) == "" {
		payload = o.DeliveredAccountText
	}
	if strings.TrimSpace(payload) == "" {
		return nil
	}
	return &UpstreamFulfillment{Type: constants.FulfillmentTypeUpstream, Status: constants.FulfillmentStatusDelivered, Payload: payload}
}

func (a *AltivoxAdapter) CreateOrder(ctx context.Context, req CreateUpstreamOrderReq) (*CreateUpstreamOrderResp, error) {
	if req.ExternalProductID == "" || req.Quantity <= 0 || req.DownstreamOrderNo == "" {
		return &CreateUpstreamOrderResp{ErrorCode: "invalid_request", ErrorMessage: "invalid AltivoxAI purchase parameters"}, nil
	}
	email, _ := req.ManualFormData["customer_email"].(string)
	if email = strings.TrimSpace(email); email != "" {
		var err error
		email, err = manualform.NormalizeEmailLines(email, req.Quantity)
		if err != nil {
			return &CreateUpstreamOrderResp{ErrorCode: "invalid_request", ErrorMessage: "AltivoxAI requires one valid email per purchased item"}, nil
		}
	}
	body := struct {
		ProductID       string `json:"productId"`
		Quantity        int    `json:"quantity"`
		ClientOrderCode string `json:"clientOrderCode"`
		CustomerEmail   string `json:"customerEmail,omitempty"`
	}{req.ExternalProductID, req.Quantity, req.DownstreamOrderNo, email}
	var order altivoxOrder
	if err := a.request(ctx, http.MethodPost, "orders", body, &order); err != nil {
		var failure *altivoxHTTPError
		if !errors.As(err, &failure) {
			return nil, err
		}
		codes := map[int]string{
			http.StatusBadRequest: "invalid_request", http.StatusUnauthorized: "unauthorized",
			http.StatusForbidden: "forbidden", http.StatusNotFound: "product_unavailable",
		}
		if code, ok := codes[failure.status]; ok {
			return &CreateUpstreamOrderResp{ErrorCode: code, ErrorMessage: err.Error()}, nil
		}
		return nil, err
	}
	if order.Success != nil && !*order.Success && order.Refunded {
		return &CreateUpstreamOrderResp{ErrorCode: "product_out_of_stock", ErrorMessage: "AltivoxAI purchase was refunded due to insufficient stock"}, nil
	}
	if order.Success == nil || !*order.Success || !validExternalOrderCode(order.Code) {
		return nil, errors.New("AltivoxAI did not confirm the purchase")
	}
	amount, currency := order.payment("")
	return &CreateUpstreamOrderResp{
		OK: true, OrderNo: order.Code, Status: order.Status, Amount: amount, Currency: currency,
		Fulfillment: order.fulfillment(),
	}, nil
}

func (a *AltivoxAdapter) GetOrder(context.Context, uint) (*UpstreamOrderDetail, error) {
	return nil, errors.New("AltivoxAI order lookup requires an order code")
}

func (a *AltivoxAdapter) GetOrderByCode(ctx context.Context, code, currency string) (*UpstreamOrderDetail, error) {
	if !validExternalOrderCode(code) {
		return nil, errors.New("invalid AltivoxAI order code")
	}
	var order altivoxOrder
	if err := a.request(ctx, http.MethodGet, "orders/"+url.PathEscape(code), nil, &order); err != nil {
		return nil, err
	}
	if order.Refunded {
		order.Status = "refunded"
	}
	if (order.Success != nil && !*order.Success && !order.Refunded) || (order.Code != "" && order.Code != code) || strings.TrimSpace(order.Status) == "" {
		return nil, errors.New("invalid AltivoxAI order details")
	}
	amount, currency := order.payment(currency)
	return &UpstreamOrderDetail{
		OrderNo: code, Status: order.Status, Amount: amount, Currency: currency,
		Fulfillment: order.fulfillment(),
	}, nil
}

func (a *AltivoxAdapter) CancelOrder(context.Context, uint) error { return ErrUpstreamCancelNotAllowed }
