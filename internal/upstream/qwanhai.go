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
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	siteconnectiondomain "github.com/dujiao-next/internal/modules/siteconnection/domain"
	"github.com/shopspring/decimal"
)

const qwanHaiAPIPath = "/api/v1/telehub/"

type QwanHaiAdapter struct {
	baseURL string
	apiKey  string
	client  *http.Client
	catalog []UpstreamProduct
}

func newQwanHaiAdapter(conn *siteconnectiondomain.Connection) (*QwanHaiAdapter, error) {
	if !ValidCanbosoBaseURL(conn.BaseURL) || strings.TrimSpace(conn.ApiSecret) == "" {
		return nil, errors.New("invalid QwanHai connection")
	}
	return &QwanHaiAdapter{
		baseURL: strings.TrimRight(conn.BaseURL, "/"), apiKey: conn.ApiSecret,
		client: &http.Client{
			Timeout:       25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (a *QwanHaiAdapter) PurchaseIdentity() string {
	sum := sha256.Sum256([]byte(a.baseURL + "\x00" + a.apiKey))
	return hex.EncodeToString(sum[:])
}

type qwanHaiHTTPError struct{ status int }

func (e *qwanHaiHTTPError) Error() string { return fmt.Sprintf("QwanHai returned HTTP %d", e.status) }

func (a *QwanHaiAdapter) request(ctx context.Context, method, endpoint string, body []byte, target any) error {
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+qwanHaiAPIPath+endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid QwanHai request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-KEY", a.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return errors.New("QwanHai request did not complete")
	}
	defer resp.Body.Close()
	if endpoint == "products" && resp.StatusCode == http.StatusTooManyRequests {
		return &catalogRateLimitError{after: retryAfterDuration(resp.Header.Get("Retry-After"), 30)}
	}
	if resp.StatusCode != http.StatusOK {
		return &qwanHaiHTTPError{status: resp.StatusCode}
	}
	const maxPayload = 16 << 20
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxPayload+1))
	if err != nil || len(payload) > maxPayload || json.Unmarshal(payload, target) != nil {
		return errors.New("invalid QwanHai response")
	}
	return nil
}

type qwanHaiResponse[T any] struct {
	Success bool `json:"success"`
	Data    T    `json:"data"`
}

func (a *QwanHaiAdapter) Ping(ctx context.Context) (*PingResult, error) {
	var response qwanHaiResponse[struct {
		Balance *decimal.Decimal `json:"balance"`
	}]
	if err := a.request(ctx, http.MethodGet, "user", nil, &response); err != nil {
		return nil, err
	}
	if !response.Success || response.Data.Balance == nil {
		return nil, errors.New("invalid QwanHai wallet response")
	}
	return &PingResult{SiteName: "QwanHai", ProtocolVersion: "v1", Balance: response.Data.Balance.String(), Currency: "VND"}, nil
}

func (a *QwanHaiAdapter) fetchProducts(ctx context.Context) ([]UpstreamProduct, error) {
	var response qwanHaiResponse[[]struct {
		ID          uint             `json:"id"`
		Name        string           `json:"name"`
		Description string           `json:"description"`
		PriceVND    *decimal.Decimal `json:"price_vnd"`
		Price       *decimal.Decimal `json:"price"`
		Stock       *int             `json:"stock"`
	}]
	if err := a.request(ctx, http.MethodGet, "products", nil, &response); err != nil {
		return nil, err
	}
	if !response.Success || response.Data == nil {
		return nil, errors.New("invalid QwanHai catalog response")
	}
	products := make([]UpstreamProduct, 0, len(response.Data))
	seen := make(map[uint]bool, len(response.Data))
	for _, item := range response.Data {
		amount := item.PriceVND
		if amount == nil {
			amount = item.Price
		}
		if item.ID == 0 || uint64(item.ID) > (1<<53)-1 || seen[item.ID] || strings.TrimSpace(item.Name) == "" ||
			amount == nil || amount.IsNegative() || item.Stock == nil {
			return nil, errors.New("invalid QwanHai catalog product")
		}
		seen[item.ID] = true
		if amount.IsZero() {
			continue
		}
		price := amount.String()
		stock, status := max(*item.Stock, 0), constants.ProductStockStatusOutOfStock
		if stock > 0 {
			status = constants.ProductStockStatusInStock
		}
		products = append(products, UpstreamProduct{
			ID: item.ID, ExternalProductID: strconv.FormatUint(uint64(item.ID), 10), Slug: fmt.Sprintf("qwanhai-%d", item.ID),
			Title: catalogText(item.Name), Description: catalogText(item.Description),
			PriceAmount: price, Currency: "VND", FulfillmentType: constants.FulfillmentTypeAuto, IsActive: true,
			SKUs: []UpstreamSKU{{ID: item.ID, SKUCode: "DEFAULT", PriceAmount: price, StockQuantity: stock, StockStatus: status, IsActive: true}},
		})
	}
	return products, nil
}

func (a *QwanHaiAdapter) ListCategories(context.Context) (*CategoryListResult, error) {
	return &CategoryListResult{Categories: []UpstreamCategory{}}, nil
}

func (a *QwanHaiAdapter) ListProducts(ctx context.Context, opts ListProductsOpts) (*ProductListResult, error) {
	page, pageSize := max(1, opts.Page), opts.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if page == 1 || a.catalog == nil {
		items, err := loadCatalogSnapshot(ctx, "qwanhai:"+a.PurchaseIdentity(), opts.ReuseSnapshot, a.fetchProducts)
		if err != nil {
			return nil, err
		}
		a.catalog = items
	}
	return paginateCatalog(a.catalog, page, pageSize), nil
}

func (a *QwanHaiAdapter) GetProduct(ctx context.Context, id uint) (*UpstreamProduct, error) {
	items, err := loadCatalogSnapshot(ctx, "qwanhai:"+a.PurchaseIdentity(), false, a.fetchProducts)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID == id {
			return &item, nil
		}
	}
	return nil, ErrUpstreamProductUnavailable
}

func (a *QwanHaiAdapter) DownloadImage(context.Context, string) (string, error) {
	return "", errors.New("QwanHai does not publish product images")
}

type qwanHaiOrder struct {
	OrderID     uint             `json:"order_id"`
	Currency    string           `json:"currency"`
	TotalAmount *decimal.Decimal `json:"total_amount"`
	Quantity    *int             `json:"quantity"`
	Accounts    []string         `json:"accounts"`
	Items       []struct {
		SKU     string `json:"sku"`
		Account string `json:"account"`
	} `json:"items"`
}

func (o qwanHaiOrder) fulfillment(quantity int) *UpstreamFulfillment {
	if o.Quantity != nil && *o.Quantity != quantity || len(o.Accounts) != quantity ||
		len(o.Items) != 0 && len(o.Items) != quantity {
		return nil
	}
	lines := make([]string, 0, quantity)
	for i, account := range o.Accounts {
		if strings.TrimSpace(account) == "" {
			return nil
		}
		if len(o.Items) != 0 {
			item := o.Items[i]
			if item.Account != account {
				return nil
			}
			// Keep the vendor warranty reference on the stored delivery line.
			if sku := strings.TrimSpace(item.SKU); validExternalOrderCode(sku) {
				account += " | SKU: " + sku
			}
		}
		lines = append(lines, account)
	}
	return &UpstreamFulfillment{
		Type: constants.FulfillmentTypeUpstream, Status: constants.FulfillmentStatusDelivered,
		Payload: strings.Join(lines, "\n"),
	}
}

func (a *QwanHaiAdapter) CreateOrder(ctx context.Context, req CreateUpstreamOrderReq) (*CreateUpstreamOrderResp, error) {
	productID, err := strconv.ParseUint(req.ExternalProductID, 10, 53)
	if err != nil || productID == 0 || req.Quantity <= 0 {
		return &CreateUpstreamOrderResp{ErrorCode: "invalid_request", ErrorMessage: "invalid QwanHai purchase parameters"}, nil
	}
	body, err := json.Marshal(struct {
		ProductID uint64 `json:"product_id"`
		Quantity  int    `json:"quantity"`
		Currency  string `json:"currency"`
	}{productID, req.Quantity, "vnd"})
	if err != nil {
		return nil, err
	}
	var response qwanHaiResponse[qwanHaiOrder]
	if err := a.request(ctx, http.MethodPost, "buy", body, &response); err != nil {
		var rejection *qwanHaiHTTPError
		if !errors.As(err, &rejection) {
			return nil, err
		}
		codes := map[int]string{
			http.StatusBadRequest: "invalid_request", http.StatusUnauthorized: "unauthorized",
			http.StatusNotFound: "product_unavailable", http.StatusConflict: "product_out_of_stock",
		}
		if code := codes[rejection.status]; code != "" {
			return &CreateUpstreamOrderResp{ErrorCode: code, ErrorMessage: err.Error()}, nil
		}
		return nil, err
	}
	order := response.Data
	if !response.Success || order.OrderID == 0 || uint64(order.OrderID) > (1<<63)-1 {
		return nil, errors.New("QwanHai did not confirm the purchase")
	}
	result := &CreateUpstreamOrderResp{
		OK: true, OrderID: order.OrderID, OrderNo: strconv.FormatUint(uint64(order.OrderID), 10),
		Status: constants.OrderStatusDelivered,
	}
	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency != "" && currency != "VND" || order.TotalAmount == nil || order.TotalAmount.IsNegative() {
		return result, nil
	}
	result.Amount, result.Currency = order.TotalAmount.String(), "VND"
	result.Fulfillment = order.fulfillment(req.Quantity)
	return result, nil
}

func (a *QwanHaiAdapter) GetOrder(context.Context, uint) (*UpstreamOrderDetail, error) {
	return nil, ErrUpstreamOrderLookupNotSupported
}

func (a *QwanHaiAdapter) CancelOrder(context.Context, uint) error { return ErrUpstreamCancelNotAllowed }
