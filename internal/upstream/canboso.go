package upstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	siteconnectiondomain "github.com/dujiao-next/internal/modules/siteconnection/domain"
	"github.com/dujiao-next/internal/shared/jsonmap"
	"github.com/shopspring/decimal"
)

const (
	canbosoAPIPath       = "/api/v2/telegram-buyer/"
	canbosoResponseLimit = 16 << 20
)

// CanbosoAdapter implements the Telegram Buyer API for account products.
type CanbosoAdapter struct {
	baseURL  string
	buyerKey string
	client   *http.Client
	images   *DujiaoNextAdapter
	// One adapter is used for the pages of a catalog scan. Keep those pages
	// on the same upstream snapshot, since Canboso has no pagination.
	catalog []UpstreamProduct
}

func newCanbosoAdapter(conn *siteconnectiondomain.Connection, uploadsDir string) (*CanbosoAdapter, error) {
	if !ValidCanbosoBaseURL(conn.BaseURL) || strings.TrimSpace(conn.ApiSecret) == "" {
		return nil, errors.New("invalid Canboso connection")
	}
	return &CanbosoAdapter{
		baseURL:  strings.TrimRight(conn.BaseURL, "/"),
		buyerKey: conn.ApiSecret,
		client: &http.Client{
			Timeout: 25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		images: NewDujiaoNextAdapter(conn, uploadsDir),
	}, nil
}

func ValidCanbosoBaseURL(value string) bool {
	target, err := url.Parse(value)
	return err == nil && target.Scheme == "https" && target.Hostname() != "" && target.User == nil &&
		strings.TrimRight(target.Path, "/") == "" && target.RawQuery == "" && !target.ForceQuery && target.Fragment == ""
}

type canbosoHTTPError struct {
	status     int
	retryAfter time.Duration
}

func (e *canbosoHTTPError) Error() string {
	return fmt.Sprintf("Canboso returned HTTP %d", e.status)
}

func (a *CanbosoAdapter) request(ctx context.Context, method, endpoint string, query url.Values, key string, body []byte, result any) error {
	target := a.baseURL + canbosoAPIPath + endpoint
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("cannot build Canboso request")
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", "application/json")
	}
	if endpoint == "orders" {
		req.Header.Set("x-buyer-key", a.buyerKey)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		// HTTP client errors can include the full URL, including the buyer key.
		return errors.New("Canboso request did not complete")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		failure := &canbosoHTTPError{status: resp.StatusCode}
		if resp.StatusCode == http.StatusTooManyRequests {
			var limited struct {
				RateLimit struct {
					RetryAfter int64 `json:"retryAfter"`
				} `json:"rateLimit"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&limited)
			failure.retryAfter = canbosoRetryAfter(resp.Header.Get("Retry-After"), limited.RateLimit.RetryAfter)
			if endpoint == "products" && failure.retryAfter <= 0 {
				failure.retryAfter = 30 * time.Second
			}
		}
		return failure
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, canbosoResponseLimit+1))
	if err != nil || len(payload) > canbosoResponseLimit || json.Unmarshal(payload, result) != nil {
		return errors.New("invalid Canboso response")
	}
	return nil
}

func canbosoRetryAfter(header string, bodySeconds int64) time.Duration {
	const maxDelay = 24 * time.Hour
	if seconds, err := strconv.ParseInt(header, 10, 64); err == nil && seconds > bodySeconds {
		bodySeconds = seconds
	}
	delay := time.Duration(min(int64(maxDelay/time.Second), max(bodySeconds, 0))) * time.Second
	if at, err := http.ParseTime(header); err == nil {
		delay = min(maxDelay, max(delay, time.Until(at)))
	}
	return delay
}

func (a *CanbosoAdapter) PurchaseIdentity() string {
	digest := sha256.Sum256([]byte(a.baseURL + "\x00" + a.buyerKey))
	return hex.EncodeToString(digest[:])
}

func (a *CanbosoAdapter) buyerQuery() url.Values {
	return url.Values{"key": {a.buyerKey}}
}

func (a *CanbosoAdapter) Ping(ctx context.Context) (*PingResult, error) {
	var response struct {
		Success  bool             `json:"success"`
		Balance  *decimal.Decimal `json:"balance"`
		Currency string           `json:"walletCurrency"`
	}
	if err := a.request(ctx, http.MethodGet, "balance", a.buyerQuery(), "", nil, &response); err != nil {
		return nil, err
	}
	if !response.Success || response.Balance == nil || !canbosoCurrency(response.Currency) {
		return nil, errors.New("invalid Canboso balance response")
	}
	return &PingResult{SiteName: "Canboso", ProtocolVersion: "v2", Balance: response.Balance.String(), Currency: response.Currency}, nil
}

type canbosoProduct struct {
	ID          string `json:"productId"`
	Name        string `json:"name"`
	Type        string `json:"productType"`
	Description string `json:"description"`
	Image       string `json:"image"`
	Price       struct {
		Amount   *decimal.Decimal `json:"amount"`
		Currency string           `json:"currency"`
	} `json:"price"`
	Availability struct {
		Available *int `json:"available"`
	} `json:"availability"`
}

// The admin catalog API uses numeric IDs and JavaScript numbers. The actual
// product ID is persisted on the mapping and is used for all purchase requests.
func canbosoCatalogID(id string) uint {
	digest := sha256.Sum256([]byte(id))
	return uint(binary.BigEndian.Uint64(digest[:])%((1<<53)-1)) + 1
}

func (a *CanbosoAdapter) fetchProducts(ctx context.Context) ([]UpstreamProduct, error) {
	var response struct {
		Success  bool             `json:"success"`
		Currency string           `json:"walletCurrency"`
		Products []canbosoProduct `json:"products"`
	}
	if err := a.request(ctx, http.MethodGet, "products", a.buyerQuery(), "", nil, &response); err != nil {
		return nil, err
	}
	if !response.Success || !canbosoCurrency(response.Currency) || response.Products == nil {
		return nil, errors.New("invalid Canboso catalog response")
	}
	products := make([]UpstreamProduct, 0, len(response.Products))
	seen := make(map[uint]bool, len(response.Products))
	for _, item := range response.Products {
		if item.Type != "account" {
			continue
		}
		if item.ID == "" || strings.TrimSpace(item.Name) == "" || item.Price.Amount == nil ||
			item.Price.Amount.IsNegative() || item.Price.Currency != response.Currency {
			return nil, errors.New("invalid Canboso account product")
		}
		if item.Price.Amount.IsZero() {
			continue
		}
		id := canbosoCatalogID(item.ID)
		if seen[id] {
			return nil, errors.New("duplicate Canboso catalog ID")
		}
		seen[id] = true
		price := item.Price.Amount.String()
		// Unknown stock is not advertised as purchasable.
		stock, stockStatus := 0, constants.ProductStockStatusOutOfStock
		if item.Availability.Available != nil && *item.Availability.Available > 0 {
			stock, stockStatus = *item.Availability.Available, constants.ProductStockStatusInStock
		}
		product := UpstreamProduct{
			ID: id, ExternalProductID: item.ID, Slug: fmt.Sprintf("canboso-%d", id),
			Title: canbosoText(item.Name), Description: canbosoText(item.Description),
			PriceAmount: price, Currency: item.Price.Currency,
			FulfillmentType: constants.FulfillmentTypeAuto, IsActive: true,
			SKUs: []UpstreamSKU{{
				ID: id, SKUCode: "DEFAULT", PriceAmount: price, StockStatus: stockStatus,
				StockQuantity: stock, IsActive: true,
			}},
		}
		if image, err := url.Parse(item.Image); err == nil && item.Image != "" && image.User == nil {
			base, _ := url.Parse(a.baseURL)
			resolved := base.ResolveReference(image)
			if resolved.Scheme == "https" && strings.EqualFold(resolved.Host, base.Host) {
				product.Images = []string{resolved.String()}
			}
		}
		products = append(products, product)
	}
	return products, nil
}

func canbosoText(value string) jsonmap.JSON {
	return jsonmap.JSON{"zh-CN": value, "zh-TW": value, "en-US": value}
}

func canbosoCurrency(value string) bool { return value == "VND" || value == "USD" }

func (a *CanbosoAdapter) ListCategories(context.Context) (*CategoryListResult, error) {
	return &CategoryListResult{Categories: []UpstreamCategory{}}, nil
}

func (a *CanbosoAdapter) ListProducts(ctx context.Context, opts ListProductsOpts) (*ProductListResult, error) {
	page, pageSize := max(1, opts.Page), opts.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if page == 1 || a.catalog == nil {
		items, err := a.loadProducts(ctx, opts.ReuseSnapshot)
		if err != nil {
			return nil, err
		}
		a.catalog = items
	}
	total := len(a.catalog)
	start, end := total, total
	if page-1 <= total/pageSize {
		start = (page - 1) * pageSize
		end = start + min(pageSize, total-start)
	}
	return &ProductListResult{
		Total: total, Items: a.catalog[start:end], Page: page, PageSize: pageSize, FullSnapshot: true,
	}, nil
}

func (a *CanbosoAdapter) GetProduct(ctx context.Context, id uint) (*UpstreamProduct, error) {
	products, err := a.loadProducts(ctx, false)
	if err != nil {
		return nil, err
	}
	for _, product := range products {
		if product.ID == id {
			return &product, nil
		}
	}
	return nil, ErrUpstreamProductUnavailable
}

func (a *CanbosoAdapter) DownloadImage(ctx context.Context, imageURL string) (string, error) {
	return a.images.DownloadImage(ctx, imageURL)
}

type canbosoAccount struct {
	User        string `json:"user"`
	Password    string `json:"password"`
	VerifyEmail string `json:"verifyEmail"`
	ExpiryText  string `json:"expiryText"`
	OtherInfo   string `json:"otherInfo"`
}

func canbosoDelivery(accounts []canbosoAccount, quantity int) *UpstreamFulfillment {
	if len(accounts) < quantity {
		return nil
	}
	flatten := strings.NewReplacer("\r\n", "\\n", "\n", "\\n", "\r", "\\n")
	lines := make([]string, 0, len(accounts))
	for _, account := range accounts {
		parts := []string{account.User, account.Password, account.VerifyEmail, account.ExpiryText, account.OtherInfo}
		for i := range parts {
			parts[i] = flatten.Replace(parts[i])
		}
		line := strings.Join(parts, " | ")
		if strings.Trim(line, " |\t") == "" {
			return nil
		}
		lines = append(lines, line)
	}
	return &UpstreamFulfillment{
		Type: constants.FulfillmentTypeUpstream, Status: constants.FulfillmentStatusDelivered,
		Payload: strings.Join(lines, "\n"),
	}
}

func (a *CanbosoAdapter) CreateOrder(ctx context.Context, req CreateUpstreamOrderReq) (*CreateUpstreamOrderResp, error) {
	if req.ExternalProductID == "" || req.Quantity <= 0 || len(req.TraceID) < 8 || len(req.TraceID) > 128 {
		return &CreateUpstreamOrderResp{ErrorCode: "invalid_request", ErrorMessage: "invalid Canboso purchase parameters"}, nil
	}
	body, err := json.Marshal(struct {
		Key       string `json:"key"`
		ProductID string `json:"product_id"`
		Quantity  int    `json:"quantity"`
	}{a.buyerKey, req.ExternalProductID, req.Quantity})
	if err != nil {
		return nil, err
	}
	var response struct {
		Success bool `json:"success"`
		Order   struct {
			Code        string `json:"orderCode"`
			Status      string `json:"status"`
			ProductID   string `json:"productId"`
			ProductType string `json:"productType"`
			Quantity    int    `json:"quantity"`
		} `json:"order"`
		Payment struct {
			Amount   *decimal.Decimal `json:"amount"`
			Currency string           `json:"currency"`
		} `json:"payment"`
		Delivery struct {
			Accounts []canbosoAccount `json:"accounts"`
		} `json:"delivery"`
	}
	err = a.request(ctx, http.MethodPost, "purchase", nil, req.TraceID, body, &response)
	if err != nil {
		var failure *canbosoHTTPError
		if !errors.As(err, &failure) {
			return nil, err
		}
		code := ""
		switch failure.status {
		case http.StatusBadRequest:
			code = "invalid_request"
		case http.StatusUnauthorized:
			code = "unauthorized"
		case http.StatusForbidden:
			code = "forbidden"
		case http.StatusNotFound:
			code = "product_unavailable"
		case http.StatusTooManyRequests:
			code = "rate_limited"
		}
		if code != "" {
			return &CreateUpstreamOrderResp{ErrorCode: code, ErrorMessage: err.Error(), RetryAfter: failure.retryAfter}, nil
		}
		return nil, err
	}
	if !response.Success || !validCanbosoOrderCode(response.Order.Code) || response.Payment.Amount == nil ||
		response.Payment.Amount.IsNegative() || !canbosoCurrency(response.Payment.Currency) {
		return nil, errors.New("invalid Canboso purchase response; check buyer order history")
	}
	result := &CreateUpstreamOrderResp{
		OK: true, OrderNo: response.Order.Code, Status: response.Order.Status,
		Amount: response.Payment.Amount.String(), Currency: response.Payment.Currency,
	}
	if strings.EqualFold(response.Order.Status, "completed") && response.Order.ProductType == "account" &&
		response.Order.Quantity == req.Quantity && (response.Order.ProductID == "" || response.Order.ProductID == req.ExternalProductID) {
		result.Fulfillment = canbosoDelivery(response.Delivery.Accounts, req.Quantity)
	}
	return result, nil
}

func validCanbosoOrderCode(code string) bool {
	return len(code) > 0 && len(code) <= 100 && strings.IndexFunc(code, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-')
	}) == -1
}

func (a *CanbosoAdapter) GetOrder(context.Context, uint) (*UpstreamOrderDetail, error) {
	return nil, errors.New("Canboso order lookup requires an order code")
}

func (a *CanbosoAdapter) GetOrderByCode(ctx context.Context, code, currency string) (*UpstreamOrderDetail, error) {
	if !validCanbosoOrderCode(code) {
		return nil, errors.New("invalid Canboso order code")
	}
	var response struct {
		Success bool `json:"success"`
		Orders  []struct {
			Code    string `json:"orderCode"`
			Status  string `json:"status"`
			Payment struct {
				VND *decimal.Decimal `json:"amountVnd"`
				USD *decimal.Decimal `json:"amountUsd"`
			} `json:"payment"`
		} `json:"orders"`
	}
	if err := a.request(ctx, http.MethodGet, "orders", url.Values{"orderCode": {code}}, "", nil, &response); err != nil {
		return nil, err
	}
	if !response.Success || len(response.Orders) != 1 || !strings.EqualFold(response.Orders[0].Code, code) {
		return nil, errors.New("invalid Canboso order history response")
	}
	order := response.Orders[0]
	detail := &UpstreamOrderDetail{OrderNo: order.Code, Status: order.Status, Currency: currency}
	switch {
	case currency == "VND" && order.Payment.VND != nil:
		detail.Amount = order.Payment.VND.String()
	case currency == "USD" && order.Payment.USD != nil:
		detail.Amount = order.Payment.USD.String()
	}
	return detail, nil
}

func (a *CanbosoAdapter) CancelOrder(context.Context, uint) error {
	return ErrUpstreamCancelNotAllowed
}
