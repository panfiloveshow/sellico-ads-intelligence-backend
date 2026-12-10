package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/uzum"
)

// UzumMarketingClient abstracts Uzum OpenAPI reads for promotions, CPO telemetry, and marketing/DRR spend.
type UzumMarketingClient interface {
	ResolveShopID(ctx context.Context, creds uzum.Credentials) (int64, error)
	GetProducts(ctx context.Context, creds uzum.Credentials, page, size int) (*uzum.ProductListPage, error)
	GetFinanceOrders(ctx context.Context, creds uzum.Credentials, fromMs, toMs int64) ([]uzum.FinanceOrderItem, error)
	GetFinanceExpenses(ctx context.Context, creds uzum.Credentials, fromMs, toMs int64) ([]uzum.FinanceExpenseItem, error)
}

// UzumCapabilities declares honest Contour A OpenAPI support for Uzum Market.
type UzumCapabilities struct {
	PricesReadWrite       bool   `json:"prices_read_write"`
	PromotionsTelemetry   bool   `json:"promotions_telemetry"`
	CPOTelemetry          bool   `json:"cpo_telemetry"`
	MarketingDRRFinance   bool   `json:"marketing_drr_finance"`
	AdsCampaignBidControl bool   `json:"ads_campaign_bid_control"`
	AdsLimitationReason   string `json:"ads_limitation_reason"`
}

// UzumPromotionItem summarizes live promo, CPO, conversion, and price recommendation data for one product/SKU.
type UzumPromotionItem struct {
	ProductID          int64           `json:"product_id"`
	SkuID              int64           `json:"sku_id"`
	Title              string          `json:"title"`
	SkuTitle           string          `json:"sku_title"`
	CurrentPriceUZS    int64           `json:"current_price_uzs"`
	QuantityActive     int64           `json:"quantity_active"`
	Viewers            int64           `json:"viewers"`
	Clicks             *int64          `json:"clicks,omitempty"`
	ConversionPercent  float64         `json:"conversion_percent"`
	ROIPercent         *float64        `json:"roi_percent,omitempty"`
	AuctionMember      bool            `json:"auction_member"`
	PromotionStatus    string          `json:"promotion_status,omitempty"`
	InOffer            bool            `json:"in_offer"`
	HasRecommendation  bool            `json:"has_recommendation"`
	MechanicType       string          `json:"mechanic_type,omitempty"`
	MechanicPriceUZS   *int64          `json:"mechanic_price_uzs,omitempty"`
	DiscountDeltaUZS   *int64          `json:"discount_delta_uzs,omitempty"`
	DiscountDeltaPct   *float64        `json:"discount_delta_pct,omitempty"`
	PromoName          string          `json:"promo_name,omitempty"`
	PromoEndTimestamp  int64           `json:"promo_end_timestamp,omitempty"`
	CPODetails         json.RawMessage `json:"cpo_details,omitempty"`
}

// UzumPromotionsReport is returned by GET /api/v1/uzum/promotions.
type UzumPromotionsReport struct {
	ShopID                int64               `json:"shop_id"`
	Currency              string              `json:"currency"`
	TotalSKUs             int                 `json:"total_skus"`
	InOfferCount          int                 `json:"in_offer_count"`
	RecommendedPromoCount int                 `json:"recommended_promo_count"`
	AuctionMemberCount    int                 `json:"auction_member_count"`
	Items                 []UzumPromotionItem `json:"items"`
	Capabilities          UzumCapabilities    `json:"capabilities"`
}

// UzumMarketingSummary is returned by GET /api/v1/uzum/marketing/summary.
type UzumMarketingSummary struct {
	ShopID               int64            `json:"shop_id"`
	Currency             string           `json:"currency"`
	PeriodDays           int              `json:"period_days"`
	UnitsSold            int64            `json:"units_sold"`
	UnitsReturned        int64            `json:"units_returned"`
	RevenueUZS           float64          `json:"revenue_uzs"`
	MarketingSpendUZS    float64          `json:"marketing_spend_uzs"`
	DRRPercent           float64          `json:"drr_percent"`
	StorageSpendUZS      float64          `json:"storage_spend_uzs"`
	PenaltiesUZS         float64          `json:"penalties_uzs"`
	OtherExpensesUZS     float64          `json:"other_expenses_uzs"`
	CommissionUZS        float64          `json:"commission_uzs"`
	LogisticsDeliveryUZS float64          `json:"logistics_delivery_uzs"`
	SellerPayoutUZS      float64          `json:"seller_payout_uzs"`
	Capabilities         UzumCapabilities `json:"capabilities"`
}

// UzumMarketingService provides real Contour A Uzum promotions, CPO telemetry, and DRR analytics.
type UzumMarketingService struct {
	client       UzumMarketingClient
	integrations UzumIntegrationSource
	tokenSource  UzumServiceTokenProvider
	logger       zerolog.Logger
	now          func() time.Time
}

// NewUzumMarketingService constructs a UzumMarketingService.
func NewUzumMarketingService(
	client UzumMarketingClient,
	integrations UzumIntegrationSource,
	tokenSource UzumServiceTokenProvider,
	logger zerolog.Logger,
) *UzumMarketingService {
	return &UzumMarketingService{
		client:       client,
		integrations: integrations,
		tokenSource:  tokenSource,
		logger:       logger,
		now:          time.Now,
	}
}

func defaultUzumCapabilities() UzumCapabilities {
	return UzumCapabilities{
		PricesReadWrite:       true,
		PromotionsTelemetry:   true,
		CPOTelemetry:          true,
		MarketingDRRFinance:   true,
		AdsCampaignBidControl: false,
		AdsLimitationReason:   "Uzum Seller OpenAPI does not expose public endpoints for creating campaigns or mutating CPO/Boost bids; promo recommendations, conversion/ROI telemetry, and finance DRR are live.",
	}
}

// GetPromotions fetches live product/SKU promo offers, recommendations, CPO telemetry, and conversion metrics.
func (s *UzumMarketingService) GetPromotions(ctx context.Context, workspaceRef, integrationID string) (*UzumPromotionsReport, error) {
	creds, err := s.resolveCredentials(ctx, workspaceRef, integrationID)
	if err != nil {
		return nil, err
	}

	shopID, err := s.client.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}
	creds.ShopID = shopID

	const pageSize = 100
	const maxPages = 20
	var items []UzumPromotionItem
	var inOfferCount, recCount, auctionCount int

	for page := 0; page < maxPages; page++ {
		batch, err := s.client.GetProducts(ctx, creds, page, pageSize)
		if err != nil {
			return nil, err
		}
		if batch == nil || len(batch.ProductList) == 0 {
			break
		}

		for _, prod := range batch.ProductList {
			roiVal := parseFlexibleFloat(prod.ROI)
			for _, sku := range prod.SKUList {
				offer := sku.SpecialOffer
				if offer == nil {
					offer = prod.SpecialOffer
				}

				currentPrice := sku.Price
				if currentPrice <= 0 {
					currentPrice = prod.Price
				}

				entry := UzumPromotionItem{
					ProductID:         prod.ProductID,
					SkuID:             sku.SkuID,
					Title:             prod.Title,
					SkuTitle:          sku.SkuTitle,
					CurrentPriceUZS:   currentPrice,
					QuantityActive:    sku.QuantityActive,
					Viewers:           prod.Viewers,
					Clicks:            prod.Clicks,
					ConversionPercent: round2(prod.Conversion),
					ROIPercent:        roiVal,
					AuctionMember:     prod.AuctionMember,
					PromotionStatus:   prod.PromotionStatus,
				}
				if len(prod.CPOAdvertisementsDetails) > 0 && string(prod.CPOAdvertisementsDetails) != "null" {
					entry.CPODetails = prod.CPOAdvertisementsDetails
				}
				if prod.AuctionMember {
					auctionCount++
				}
				if offer != nil {
					entry.InOffer = offer.InOffer
					entry.HasRecommendation = offer.HasRecommendation
					entry.MechanicType = offer.MechanicType
					entry.MechanicPriceUZS = offer.MechanicPrice
					entry.PromoName = offer.EffectiveName()
					entry.PromoEndTimestamp = offer.EndDate

					if offer.InOffer {
						inOfferCount++
					}
					if offer.HasRecommendation {
						recCount++
					}
					if offer.MechanicPrice != nil && *offer.MechanicPrice > 0 && currentPrice > 0 {
						delta := currentPrice - *offer.MechanicPrice
						pct := round2((float64(delta) / float64(currentPrice)) * 100)
						entry.DiscountDeltaUZS = &delta
						entry.DiscountDeltaPct = &pct
					}
				}

				items = append(items, entry)
			}
		}

		if len(batch.ProductList) < pageSize {
			break
		}
	}

	if items == nil {
		items = []UzumPromotionItem{}
	}

	return &UzumPromotionsReport{
		ShopID:                shopID,
		Currency:              "UZS",
		TotalSKUs:             len(items),
		InOfferCount:          inOfferCount,
		RecommendedPromoCount: recCount,
		AuctionMemberCount:    auctionCount,
		Items:                 items,
		Capabilities:          defaultUzumCapabilities(),
	}, nil
}

// GetMarketingSummary computes real UZS revenue, marketing/boost spend, DRR %, and non-logistics overhead.
func (s *UzumMarketingService) GetMarketingSummary(ctx context.Context, workspaceRef, integrationID string, days int) (*UzumMarketingSummary, error) {
	if days <= 0 {
		days = 30
	}
	if days > 90 {
		days = 90
	}

	creds, err := s.resolveCredentials(ctx, workspaceRef, integrationID)
	if err != nil {
		return nil, err
	}

	shopID, err := s.client.ResolveShopID(ctx, creds)
	if err != nil {
		return nil, err
	}
	creds.ShopID = shopID

	now := s.now()
	toMs := now.UnixMilli()
	fromMs := now.AddDate(0, 0, -days).UnixMilli()

	orders, err := s.client.GetFinanceOrders(ctx, creds, fromMs, toMs)
	if err != nil {
		return nil, err
	}

	expenses, err := s.client.GetFinanceExpenses(ctx, creds, fromMs, toMs)
	if err != nil {
		return nil, err
	}

	var unitsSold, unitsReturned int64
	var revenue, commission, logistics, payout float64

	for _, ord := range orders {
		status := strings.ToUpper(strings.TrimSpace(ord.Status))
		unitsReturned += ord.AmountReturns
		if status == "CANCELED" || status == "CANCELLED" || ord.Amount <= 0 {
			continue
		}
		unitPrice := ord.SellPrice
		if unitPrice <= 0 {
			unitPrice = ord.SellerPrice
		}
		unitsSold += ord.Amount
		revenue += unitPrice * float64(ord.Amount)
		commission += ord.Commission
		logistics += ord.LogisticDeliveryFee
		payout += ord.SellerProfit
	}

	var marketing, storage, penalties, other float64
	for _, exp := range expenses {
		status := strings.ToUpper(strings.TrimSpace(exp.Status))
		if status == "CANCELED" || status == "CANCELLED" {
			continue
		}
		source := strings.ToLower(strings.TrimSpace(exp.Source))
		code := strings.ToLower(strings.TrimSpace(exp.Code))
		name := strings.ToLower(strings.TrimSpace(exp.Name))

		// Anti-double-logistics guard: delivery/return logistics are already accounted in /v1/finance/orders.
		if code == "logistics-volume" || code == "return-logistics-volume" || strings.Contains(source, "logistik") || strings.Contains(source, "логистик") {
			continue
		}

		sign := 1.0
		if strings.EqualFold(strings.TrimSpace(exp.Type), "INCOME") {
			sign = -1.0
		}
		net := exp.PaymentPrice * sign

		switch {
		case strings.Contains(source, "market") || strings.Contains(source, "реклам") || strings.Contains(source, "продвиж") || strings.Contains(name, "reklama") || strings.Contains(name, "boost") || strings.Contains(name, "cpo") || strings.Contains(code, "marketing") || strings.Contains(code, "boost"):
			marketing += net
		case source == "ombor" || strings.Contains(source, "склад") || strings.Contains(source, "хранен") || strings.Contains(name, "saqlash") || strings.Contains(name, "хранен"):
			storage += net
		case strings.Contains(source, "jarima") || strings.Contains(source, "штраф") || strings.Contains(name, "jarima") || strings.Contains(name, "штраф"):
			penalties += net
		default:
			other += net
		}
	}

	drr := 0.0
	if revenue > 0 && marketing > 0 {
		drr = round2((marketing / revenue) * 100)
	}

	return &UzumMarketingSummary{
		ShopID:               shopID,
		Currency:             "UZS",
		PeriodDays:           days,
		UnitsSold:            unitsSold,
		UnitsReturned:        unitsReturned,
		RevenueUZS:           round2(revenue),
		MarketingSpendUZS:    round2(marketing),
		DRRPercent:           drr,
		StorageSpendUZS:      round2(storage),
		PenaltiesUZS:         round2(penalties),
		OtherExpensesUZS:     round2(other),
		CommissionUZS:        round2(commission),
		LogisticsDeliveryUZS: round2(logistics),
		SellerPayoutUZS:      round2(payout),
		Capabilities:         defaultUzumCapabilities(),
	}, nil
}

func (s *UzumMarketingService) resolveCredentials(ctx context.Context, workspaceRef, integrationID string) (uzum.Credentials, error) {
	if s == nil || s.integrations == nil || s.tokenSource == nil {
		return uzum.Credentials{}, errors.New("uzum integration provider is not configured")
	}
	integrationID = strings.TrimSpace(integrationID)
	if integrationID == "" {
		return uzum.Credentials{}, fmt.Errorf("%w: integration_id is required", ErrUzumPriceValidation)
	}

	serviceToken, err := s.tokenSource.Get(ctx)
	if err != nil {
		return uzum.Credentials{}, fmt.Errorf("uzum resolve service token: %w", err)
	}

	integration, err := s.integrations.GetIntegration(ctx, serviceToken, integrationID)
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

func parseFlexibleFloat(raw json.RawMessage) *float64 {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	trimmed = strings.Trim(trimmed, `"`)
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	rounded := round2(v)
	return &rounded
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
