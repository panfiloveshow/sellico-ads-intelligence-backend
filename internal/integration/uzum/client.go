package uzum

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const (
	// DefaultBaseURL is the official Uzum Market Seller OpenAPI base URL (Contour A).
	DefaultBaseURL = "https://api-seller.uzum.uz/api/seller-openapi"
	// DefaultUserAgent is required because Cloudflare blocks bare default HTTP clients.
	DefaultUserAgent = "Sellico-Uzum/1.0"

	// MinPriceUZS and MaxPriceUZS match Uzum OpenAPI NewPriceSku schema bounds.
	MinPriceUZS int64 = 1
	MaxPriceUZS int64 = 999_999_000
)

var (
	ErrUnauthorized = errors.New("uzum: unauthorized or forbidden")
	ErrRateLimited  = errors.New("uzum: rate limited after retries")
	ErrInvalidInput = errors.New("uzum: invalid request input")
)

// Credentials holds Contour A Seller OpenAPI credentials for a single Uzum shop.
type Credentials struct {
	APIKey string
	ShopID int64
}

// Shop represents a seller shop returned by GET /v1/shops.
type Shop struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// SpecialOffer captures active Uzum promotion mechanics on a SKU (live OpenAPI: skuList[].specialOffer).
type SpecialOffer struct {
	InOffer           bool   `json:"inOffer,omitempty"`
	HasRecommendation bool   `json:"hasRecommendation,omitempty"`
	MechanicType      string `json:"mechanicType,omitempty"`
	MechanicPrice     *int64 `json:"mechanicPrice,omitempty"`
	PromoName         string `json:"promoName,omitempty"`
	Name              string `json:"name,omitempty"`
	EndDate           int64  `json:"endDate,omitempty"`
}

// EffectiveName returns promoName (live Uzum field) with fallback to name.
func (s *SpecialOffer) EffectiveName() string {
	if s == nil {
		return ""
	}
	if strings.TrimSpace(s.PromoName) != "" {
		return s.PromoName
	}
	return s.Name
}

// SKUItem represents a single SKU entry inside GET /v1/product/shop/{shopId}.
type SKUItem struct {
	SkuID          int64         `json:"skuId"`
	SkuTitle       string        `json:"skuTitle"`
	SkuFullTitle   string        `json:"skuFullTitle,omitempty"`
	Price          int64         `json:"price"`
	FullPrice      *int64        `json:"fullPrice,omitempty"`
	PurchasePrice  *int64        `json:"purchasePrice,omitempty"`
	QuantityActive int64         `json:"quantityActive"`
	SpecialOffer   *SpecialOffer `json:"specialOffer,omitempty"`
}

// ProductItem represents a product row returned by GET /v1/product/shop/{shopId}.
type ProductItem struct {
	ProductID                int64           `json:"productId"`
	Title                    string          `json:"title"`
	Price                    int64           `json:"price"`
	Viewers                  int64           `json:"viewers"`
	Clicks                   *int64          `json:"clicks,omitempty"`
	Conversion               float64         `json:"conversion"`
	ROI                      json.RawMessage `json:"roi,omitempty"`
	AuctionMember            bool            `json:"auctionMember"`
	PromotionStatus          string          `json:"promotionStatus,omitempty"`
	CPOAdvertisementsDetails json.RawMessage `json:"cpoAdvertisementsDetails,omitempty"`
	SpecialOffer             *SpecialOffer   `json:"specialOffer,omitempty"`
	SKUList                  []SKUItem       `json:"skuList"`
}

// FinanceOrderItem represents one item from GET /v1/finance/orders.
type FinanceOrderItem struct {
	OrderID             int64   `json:"orderId"`
	ProductID           int64   `json:"productId"`
	Status              string  `json:"status"`
	Amount              int64   `json:"amount"`
	AmountReturns       int64   `json:"amountReturns"`
	SellPrice           float64 `json:"sellPrice"`
	SellerPrice         float64 `json:"sellerPrice"`
	Commission          float64 `json:"commission"`
	LogisticDeliveryFee float64 `json:"logisticDeliveryFee"`
	SellerProfit        float64 `json:"sellerProfit"`
}

// FinanceExpenseItem represents one payment entry from GET /v1/finance/expenses.
type FinanceExpenseItem struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	Source       string  `json:"source"`
	Code         string  `json:"code"`
	PaymentPrice float64 `json:"paymentPrice"`
	Amount       int64   `json:"amount"`
	Status       string  `json:"status"`
	Type         string  `json:"type"`
	DateService  int64   `json:"dateService"`
}

// ProductListPage is a paginated result from GET /v1/product/shop/{shopId}.
// Live Uzum OpenAPI returns totalProductsAmount; totalElements is kept as fallback.
type ProductListPage struct {
	ProductList         []ProductItem `json:"productList"`
	TotalProductsAmount int64         `json:"totalProductsAmount"`
	TotalElements       int64         `json:"totalElements"`
}

// Total returns the total product count from totalProductsAmount (or fallback totalElements).
func (p *ProductListPage) Total() int64 {
	if p == nil {
		return 0
	}
	if p.TotalProductsAmount > 0 {
		return p.TotalProductsAmount
	}
	if p.TotalElements > 0 {
		return p.TotalElements
	}
	return int64(len(p.ProductList))
}

// NewPriceSKU matches Uzum OpenAPI #/components/schemas/NewPriceSku.
type NewPriceSKU struct {
	SkuID     int64  `json:"skuId"`
	SkuTitle  string `json:"skuTitle,omitempty"`
	SellPrice int64  `json:"sellPrice"`
	FullPrice int64  `json:"fullPrice,omitempty"`
}

// SendPriceDataRequest matches Uzum OpenAPI #/components/schemas/SendPriceData.
type SendPriceDataRequest struct {
	ProductID int64         `json:"productId"`
	SKUList   []NewPriceSKU `json:"skuList"`
}

// APIError captures non-2xx HTTP responses from Uzum OpenAPI.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("uzum api error (status %d): %s", e.StatusCode, e.Body)
}

// Client is a rate-limited Contour A client for Uzum Seller OpenAPI.
type Client struct {
	baseURL    string
	userAgent  string
	httpClient *http.Client
	limiter    *rate.Limiter
}

// NewClient constructs a Uzum OpenAPI client honoring the 2 req/sec (burst=2) limit.
func NewClient(baseURL string) *Client {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		trimmed = DefaultBaseURL
	}
	return &Client{
		baseURL:   trimmed,
		userAgent: DefaultUserAgent,
		httpClient: &http.Client{
			Timeout: 25 * time.Second,
		},
		limiter: rate.NewLimiter(rate.Limit(2), 2),
	}
}

// WithHTTPClient overrides the underlying HTTP client (primarily for tests).
func (c *Client) WithHTTPClient(hc *http.Client) *Client {
	if hc != nil {
		c.httpClient = hc
	}
	return c
}

// WithLimiter overrides the rate limiter (primarily for tests).
func (c *Client) WithLimiter(l *rate.Limiter) *Client {
	if l != nil {
		c.limiter = l
	}
	return c
}

// GetShops returns all Uzum shops accessible with creds.APIKey via GET /v1/shops.
func (c *Client) GetShops(ctx context.Context, creds Credentials) ([]Shop, error) {
	body, err := c.doJSON(ctx, creds, http.MethodGet, "/v1/shops", nil, nil)
	if err != nil {
		return nil, err
	}

	var direct []Shop
	if err := json.Unmarshal(body, &direct); err == nil {
		return direct, nil
	}

	var envelope struct {
		Payload []Shop `json:"payload"`
		Data    []Shop `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("uzum decode shops: %w", err)
	}
	if envelope.Payload != nil {
		return envelope.Payload, nil
	}
	return envelope.Data, nil
}

// ResolveShopID returns creds.ShopID if positive, or resolves the first shop via GET /v1/shops.
func (c *Client) ResolveShopID(ctx context.Context, creds Credentials) (int64, error) {
	if creds.ShopID > 0 {
		return creds.ShopID, nil
	}
	shops, err := c.GetShops(ctx, creds)
	if err != nil {
		return 0, err
	}
	for _, s := range shops {
		if s.ID > 0 {
			return s.ID, nil
		}
	}
	return 0, fmt.Errorf("%w: no shops found for uzum api key", ErrInvalidInput)
}

// GetProducts fetches a page of products and SKU prices via GET /v1/product/shop/{shopId}.
func (c *Client) GetProducts(ctx context.Context, creds Credentials, page, size int) (*ProductListPage, error) {
	shopID, err := c.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}
	if page < 0 {
		page = 0
	}
	if size <= 0 || size > 100 {
		size = 50
	}

	q := url.Values{}
	q.Set("page", strconv.Itoa(page))
	q.Set("size", strconv.Itoa(size))
	q.Set("filter", "ALL")

	path := fmt.Sprintf("/v1/product/shop/%d", shopID)
	body, err := c.doJSON(ctx, creds, http.MethodGet, path, q, nil)
	if err != nil {
		return nil, err
	}

	var direct ProductListPage
	if err := json.Unmarshal(body, &direct); err == nil && (direct.ProductList != nil || direct.Total() > 0) {
		return &direct, nil
	}

	var envelope struct {
		Payload *ProductListPage `json:"payload"`
		Data    *ProductListPage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("uzum decode products: %w", err)
	}
	if envelope.Payload != nil {
		return envelope.Payload, nil
	}
	if envelope.Data != nil {
		return envelope.Data, nil
	}
	return &ProductListPage{ProductList: []ProductItem{}}, nil
}

// GetFinanceOrders fetches paginated financial order items via GET /v1/finance/orders.
func (c *Client) GetFinanceOrders(ctx context.Context, creds Credentials, fromMs, toMs int64) ([]FinanceOrderItem, error) {
	shopID, err := c.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}

	const pageSize = 100
	const maxPages = 50
	var all []FinanceOrderItem

	for page := 0; page < maxPages; page++ {
		q := url.Values{}
		q.Set("shopIds", strconv.FormatInt(shopID, 10))
		q.Set("dateFrom", strconv.FormatInt(fromMs, 10))
		q.Set("dateTo", strconv.FormatInt(toMs, 10))
		q.Set("page", strconv.Itoa(page))
		q.Set("size", strconv.Itoa(pageSize))
		q.Set("group", "false")

		body, err := c.doJSON(ctx, creds, http.MethodGet, "/v1/finance/orders", q, nil)
		if err != nil {
			return nil, err
		}

		var resp struct {
			OrderItems []FinanceOrderItem `json:"orderItems"`
			Data       *struct {
				OrderItems []FinanceOrderItem `json:"orderItems"`
			} `json:"data"`
			Payload *struct {
				OrderItems []FinanceOrderItem `json:"orderItems"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("uzum decode finance orders: %w", err)
		}

		items := resp.OrderItems
		if items == nil && resp.Data != nil {
			items = resp.Data.OrderItems
		}
		if items == nil && resp.Payload != nil {
			items = resp.Payload.OrderItems
		}
		all = append(all, items...)
		if len(items) < pageSize {
			break
		}
	}

	return all, nil
}

// GetFinanceExpenses fetches paginated shop expenses via GET /v1/finance/expenses.
func (c *Client) GetFinanceExpenses(ctx context.Context, creds Credentials, fromMs, toMs int64) ([]FinanceExpenseItem, error) {
	shopID, err := c.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}

	const pageSize = 100
	const maxPages = 50
	var all []FinanceExpenseItem

	for page := 0; page < maxPages; page++ {
		q := url.Values{}
		q.Set("shopIds", strconv.FormatInt(shopID, 10))
		q.Set("dateFrom", strconv.FormatInt(fromMs, 10))
		q.Set("dateTo", strconv.FormatInt(toMs, 10))
		q.Set("page", strconv.Itoa(page))
		q.Set("size", strconv.Itoa(pageSize))

		body, err := c.doJSON(ctx, creds, http.MethodGet, "/v1/finance/expenses", q, nil)
		if err != nil {
			return nil, err
		}

		var resp struct {
			Payments []FinanceExpenseItem `json:"payments"`
			Payload  *struct {
				Payments []FinanceExpenseItem `json:"payments"`
			} `json:"payload"`
			Data *struct {
				Payments []FinanceExpenseItem `json:"payments"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("uzum decode finance expenses: %w", err)
		}

		items := resp.Payments
		if items == nil && resp.Payload != nil {
			items = resp.Payload.Payments
		}
		if items == nil && resp.Data != nil {
			items = resp.Data.Payments
		}
		all = append(all, items...)
		if len(items) < pageSize {
			break
		}
	}

	return all, nil
}

// SendPriceData updates SKU prices for a product via POST /v1/product/{shopId}/sendPriceData.
func (c *Client) SendPriceData(ctx context.Context, creds Credentials, req SendPriceDataRequest) error {
	if err := ValidateSendPriceData(req); err != nil {
		return err
	}
	shopID, err := c.ResolveShopID(ctx, creds)
	if err != nil {
		return err
	}

	path := fmt.Sprintf("/v1/product/%d/sendPriceData", shopID)
	_, err = c.doJSON(ctx, creds, http.MethodPost, path, nil, req)
	return err
}

// ValidateSendPriceData verifies Uzum OpenAPI bounds for SendPriceDataRequest.
func ValidateSendPriceData(req SendPriceDataRequest) error {
	if req.ProductID <= 0 {
		return fmt.Errorf("%w: productId must be positive", ErrInvalidInput)
	}
	if len(req.SKUList) == 0 {
		return fmt.Errorf("%w: skuList must not be empty", ErrInvalidInput)
	}
	for i, sku := range req.SKUList {
		if sku.SkuID <= 0 {
			return fmt.Errorf("%w: skuList[%d].skuId must be positive", ErrInvalidInput, i)
		}
		if sku.SellPrice < MinPriceUZS || sku.SellPrice > MaxPriceUZS {
			return fmt.Errorf("%w: skuList[%d].sellPrice (%d) outside [%d..%d] UZS", ErrInvalidInput, i, sku.SellPrice, MinPriceUZS, MaxPriceUZS)
		}
		if sku.FullPrice != 0 {
			if sku.FullPrice < MinPriceUZS || sku.FullPrice > MaxPriceUZS {
				return fmt.Errorf("%w: skuList[%d].fullPrice (%d) outside [%d..%d] UZS", ErrInvalidInput, i, sku.FullPrice, MinPriceUZS, MaxPriceUZS)
			}
			if sku.FullPrice < sku.SellPrice {
				return fmt.Errorf("%w: skuList[%d].fullPrice (%d) must be >= sellPrice (%d)", ErrInvalidInput, i, sku.FullPrice, sku.SellPrice)
			}
		}
	}
	return nil
}

func (c *Client) doJSON(ctx context.Context, creds Credentials, method, path string, query url.Values, payload any) ([]byte, error) {
	token := strings.TrimSpace(creds.APIKey)
	if token == "" {
		return nil, fmt.Errorf("%w: empty api key", ErrUnauthorized)
	}

	var encoded []byte
	if payload != nil {
		var err error
		encoded, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("uzum marshal payload: %w", err)
		}
	}

	fullURL := c.baseURL + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if c.limiter != nil {
			if err := c.limiter.Wait(ctx); err != nil {
				return nil, err
			}
		}

		var bodyReader io.Reader
		if encoded != nil {
			bodyReader = bytes.NewReader(encoded)
		}

		httpReq, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("uzum build request: %w", err)
		}
		// Uzum Seller OpenAPI requires raw API key without Bearer prefix and an explicit User-Agent.
		httpReq.Header.Set("Authorization", token)
		httpReq.Header.Set("Accept", "application/json")
		httpReq.Header.Set("Accept-Language", "ru-RU")
		httpReq.Header.Set("User-Agent", c.userAgent)
		if encoded != nil {
			httpReq.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("uzum request failed: %w", err)
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("uzum read response: %w", readErr)
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return respBody, nil
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("%w (status %d)", ErrUnauthorized, resp.StatusCode)
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			if attempt < maxAttempts {
				backoff := time.Duration(attempt) * 1500 * time.Millisecond
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(backoff):
					continue
				}
			}
			return nil, ErrRateLimited
		}

		snippet := strings.TrimSpace(string(respBody))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Body:       snippet,
		}
	}

	return nil, ErrRateLimited
}
