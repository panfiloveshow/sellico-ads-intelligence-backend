package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/sellico"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/uzum"
)

// UzumPriceClient abstracts the Contour A Uzum OpenAPI price client.
type UzumPriceClient interface {
	ResolveShopID(ctx context.Context, creds uzum.Credentials) (int64, error)
	GetProducts(ctx context.Context, creds uzum.Credentials, page, size int) (*uzum.ProductListPage, error)
	SendPriceData(ctx context.Context, creds uzum.Credentials, req uzum.SendPriceDataRequest) error
}

// UzumIntegrationSource resolves full integration credentials from Sellico (placesales_api).
type UzumIntegrationSource interface {
	GetIntegration(ctx context.Context, serviceToken, integrationID string) (*sellico.IntegrationFull, error)
}

// UzumServiceTokenProvider supplies the service-account bearer token for Sellico API calls.
type UzumServiceTokenProvider interface {
	Get(ctx context.Context) (string, error)
}

// UzumSKUPriceView is a normalized SKU price row returned to CRM/frontend (integer UZS).
type UzumSKUPriceView struct {
	SkuID            int64  `json:"sku_id"`
	SkuTitle         string `json:"sku_title"`
	SellPriceUZS     int64  `json:"sell_price_uzs"`
	FullPriceUZS     *int64 `json:"full_price_uzs,omitempty"`
	PurchaseUZS      *int64 `json:"purchase_price_uzs,omitempty"`
	QuantityActive   int64  `json:"quantity_active"`
	MechanicPriceUZS *int64 `json:"mechanic_price_uzs,omitempty"`
	SpecialOfferName string `json:"special_offer_name,omitempty"`
}

// UzumProductPriceView represents one Uzum product with its SKU prices and promo floor.
type UzumProductPriceView struct {
	ProductID        int64              `json:"product_id"`
	Title            string             `json:"title"`
	PriceUZS         int64              `json:"price_uzs"`
	MechanicPriceUZS *int64             `json:"mechanic_price_uzs,omitempty"`
	SpecialOfferName string             `json:"special_offer_name,omitempty"`
	Currency         string             `json:"currency"`
	SKUs             []UzumSKUPriceView `json:"skus"`
}

// UzumProductPricesPage is the paginated output of ListPrices.
type UzumProductPricesPage struct {
	ShopID   int64                  `json:"shop_id"`
	Currency string                 `json:"currency"`
	Total    int64                  `json:"total"`
	Page     int                    `json:"page"`
	Size     int                    `json:"size"`
	Items    []UzumProductPriceView `json:"items"`
}

// UzumPriceUpdateItem defines a single SKU price update in UZS with optional margin floor.
type UzumPriceUpdateItem struct {
	SkuID       int64  `json:"sku_id"`
	SkuTitle    string `json:"sku_title,omitempty"`
	SellPrice   int64  `json:"sell_price_uzs"`
	FullPrice   int64  `json:"full_price_uzs,omitempty"`
	MinPriceUZS *int64 `json:"min_price_uzs,omitempty"`
}

// ApplyUzumPriceRequest applies one product's SKU price changes directly via Uzum OpenAPI.
type ApplyUzumPriceRequest struct {
	IntegrationID string                `json:"integration_id"`
	ProductID     int64                 `json:"product_id"`
	Items         []UzumPriceUpdateItem `json:"items"`
}

// ApplyUzumPriceReceipt confirms direct Uzum OpenAPI execution.
type ApplyUzumPriceReceipt struct {
	IntegrationID string `json:"integration_id"`
	ShopID        int64  `json:"shop_id"`
	ProductID     int64  `json:"product_id"`
	UpdatedSKUs   int    `json:"updated_skus"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`
}

var (
	ErrUzumPriceValidation   = errors.New("uzum price validation failed")
	ErrUzumIntegrationScope  = errors.New("uzum integration scope denied or not uzum")
	ErrUzumMarginFloorBreach = errors.New("uzum price violates minimum margin floor")
)

// UzumPriceExecutor executes direct Contour A price reads and updates for Uzum Market.
type UzumPriceExecutor struct {
	uzumClient   UzumPriceClient
	integrations UzumIntegrationSource
	tokenSource  UzumServiceTokenProvider
	logger       zerolog.Logger
}

// NewUzumPriceExecutor constructs a direct Uzum OpenAPI price executor.
func NewUzumPriceExecutor(
	uzumClient UzumPriceClient,
	integrations UzumIntegrationSource,
	tokenSource UzumServiceTokenProvider,
	logger zerolog.Logger,
) *UzumPriceExecutor {
	return &UzumPriceExecutor{
		uzumClient:   uzumClient,
		integrations: integrations,
		tokenSource:  tokenSource,
		logger:       logger,
	}
}

// ListPrices reads current Uzum SKU prices directly via GET /v1/product/shop/{shopId}.
func (e *UzumPriceExecutor) ListPrices(ctx context.Context, workspaceRef, integrationID string, page, size int) (*UzumProductPricesPage, error) {
	creds, err := e.resolveCredentials(ctx, workspaceRef, integrationID)
	if err != nil {
		return nil, err
	}
	return e.ListPricesWithCredentials(ctx, creds, page, size)
}

// ListPricesWithCredentials reads current Uzum SKU prices using resolved credentials.
func (e *UzumPriceExecutor) ListPricesWithCredentials(ctx context.Context, creds uzum.Credentials, page, size int) (*UzumProductPricesPage, error) {
	if e == nil || e.uzumClient == nil {
		return nil, errors.New("uzum price executor is not configured")
	}
	shopID, err := e.uzumClient.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}
	creds.ShopID = shopID

	raw, err := e.uzumClient.GetProducts(ctx, creds, page, size)
	if err != nil {
		return nil, err
	}

	items := make([]UzumProductPriceView, 0, len(raw.ProductList))
	for _, p := range raw.ProductList {
		skus := make([]UzumSKUPriceView, 0, len(p.SKUList))
		var minMechanicPrice *int64
		var productOfferName string

		for _, s := range p.SKUList {
			skuView := UzumSKUPriceView{
				SkuID:          s.SkuID,
				SkuTitle:       s.SkuTitle,
				SellPriceUZS:   s.Price,
				FullPriceUZS:   s.FullPrice,
				PurchaseUZS:    s.PurchasePrice,
				QuantityActive: s.QuantityActive,
			}
			if s.SpecialOffer != nil {
				skuView.MechanicPriceUZS = s.SpecialOffer.MechanicPrice
				skuView.SpecialOfferName = s.SpecialOffer.EffectiveName()
				if s.SpecialOffer.MechanicPrice != nil {
					if minMechanicPrice == nil || *s.SpecialOffer.MechanicPrice < *minMechanicPrice {
						val := *s.SpecialOffer.MechanicPrice
						minMechanicPrice = &val
					}
				}
				if productOfferName == "" && skuView.SpecialOfferName != "" {
					productOfferName = skuView.SpecialOfferName
				}
			}
			skus = append(skus, skuView)
		}
		view := UzumProductPriceView{
			ProductID:        p.ProductID,
			Title:            p.Title,
			PriceUZS:         p.Price,
			MechanicPriceUZS: minMechanicPrice,
			SpecialOfferName: productOfferName,
			Currency:         "UZS",
			SKUs:             skus,
		}
		if view.MechanicPriceUZS == nil && p.SpecialOffer != nil {
			view.MechanicPriceUZS = p.SpecialOffer.MechanicPrice
		}
		if view.SpecialOfferName == "" && p.SpecialOffer != nil {
			view.SpecialOfferName = p.SpecialOffer.EffectiveName()
		}
		items = append(items, view)
	}

	return &UzumProductPricesPage{
		ShopID:   shopID,
		Currency: "UZS",
		Total:    raw.Total(),
		Page:     page,
		Size:     size,
		Items:    items,
	}, nil
}

// ApplyPrices validates margin floors & UZS bounds and applies prices via POST /v1/product/{shopId}/sendPriceData.
func (e *UzumPriceExecutor) ApplyPrices(ctx context.Context, workspaceRef string, req ApplyUzumPriceRequest) (*ApplyUzumPriceReceipt, error) {
	creds, err := e.resolveCredentials(ctx, workspaceRef, req.IntegrationID)
	if err != nil {
		return nil, err
	}
	return e.ApplyPricesWithCredentials(ctx, creds, req)
}

// ApplyPricesWithCredentials executes price updates directly with resolved Uzum credentials.
func (e *UzumPriceExecutor) ApplyPricesWithCredentials(ctx context.Context, creds uzum.Credentials, req ApplyUzumPriceRequest) (*ApplyUzumPriceReceipt, error) {
	if e == nil || e.uzumClient == nil {
		return nil, errors.New("uzum price executor is not configured")
	}
	if req.ProductID <= 0 || len(req.Items) == 0 {
		return nil, fmt.Errorf("%w: product_id and non-empty items are required", ErrUzumPriceValidation)
	}

	skuList := make([]uzum.NewPriceSKU, 0, len(req.Items))
	for i, item := range req.Items {
		if item.SkuID <= 0 {
			return nil, fmt.Errorf("%w: items[%d].sku_id must be positive", ErrUzumPriceValidation, i)
		}
		if item.MinPriceUZS != nil && item.SellPrice < *item.MinPriceUZS {
			return nil, fmt.Errorf(
				"%w: sku %d sell_price_uzs (%d) is below min_price_uzs (%d)",
				ErrUzumMarginFloorBreach, item.SkuID, item.SellPrice, *item.MinPriceUZS,
			)
		}
		skuList = append(skuList, uzum.NewPriceSKU{
			SkuID:     item.SkuID,
			SkuTitle:  item.SkuTitle,
			SellPrice: item.SellPrice,
			FullPrice: item.FullPrice,
		})
	}

	sendReq := uzum.SendPriceDataRequest{
		ProductID: req.ProductID,
		SKUList:   skuList,
	}
	if err := uzum.ValidateSendPriceData(sendReq); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUzumPriceValidation, err)
	}

	shopID, err := e.uzumClient.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}
	creds.ShopID = shopID

	if err := e.uzumClient.SendPriceData(ctx, creds, sendReq); err != nil {
		return nil, err
	}

	e.logger.Info().
		Str("integration_id", req.IntegrationID).
		Int64("shop_id", shopID).
		Int64("product_id", req.ProductID).
		Int("updated_skus", len(skuList)).
		Msg("uzum prices applied via OpenAPI")

	return &ApplyUzumPriceReceipt{
		IntegrationID: req.IntegrationID,
		ShopID:        shopID,
		ProductID:     req.ProductID,
		UpdatedSKUs:   len(skuList),
		Currency:      "UZS",
		Status:        "applied",
	}, nil
}

func (e *UzumPriceExecutor) resolveCredentials(ctx context.Context, workspaceRef, integrationID string) (uzum.Credentials, error) {
	if e == nil || e.integrations == nil || e.tokenSource == nil {
		return uzum.Credentials{}, errors.New("uzum integration provider is not configured")
	}
	integrationID = strings.TrimSpace(integrationID)
	if integrationID == "" {
		return uzum.Credentials{}, fmt.Errorf("%w: integration_id is required", ErrUzumPriceValidation)
	}

	serviceToken, err := e.tokenSource.Get(ctx)
	if err != nil {
		return uzum.Credentials{}, fmt.Errorf("uzum resolve service token: %w", err)
	}

	integration, err := e.integrations.GetIntegration(ctx, serviceToken, integrationID)
	if err != nil {
		return uzum.Credentials{}, err
	}
	if integration == nil {
		return uzum.Credentials{}, ErrUzumIntegrationScope
	}
	if workspaceRef != "" && integration.WorkspaceID != "" && integration.WorkspaceID != workspaceRef {
		return uzum.Credentials{}, ErrUzumIntegrationScope
	}
	if !strings.Contains(strings.ToLower(strings.TrimSpace(integration.Type)), "uzum") {
		return uzum.Credentials{}, ErrUzumIntegrationScope
	}
	if strings.TrimSpace(integration.APIKey) == "" {
		return uzum.Credentials{}, fmt.Errorf("%w: uzum api_key is empty", ErrUzumIntegrationScope)
	}

	var shopID int64
	if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(integration.ClientID), 10, 64); parseErr == nil && parsed > 0 {
		shopID = parsed
	}

	return uzum.Credentials{
		APIKey: integration.APIKey,
		ShopID: shopID,
	}, nil
}
