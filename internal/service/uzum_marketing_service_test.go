package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/sellico"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/uzum"
)

type stubUzumMarketingClient struct {
	products *uzum.ProductListPage
	orders   []uzum.FinanceOrderItem
	expenses []uzum.FinanceExpenseItem
}

func (s *stubUzumMarketingClient) ResolveShopID(_ context.Context, creds uzum.Credentials) (int64, error) {
	if creds.ShopID > 0 {
		return creds.ShopID, nil
	}
	return 93581, nil
}

func (s *stubUzumMarketingClient) GetProducts(_ context.Context, _ uzum.Credentials, page, _ int) (*uzum.ProductListPage, error) {
	if page > 0 {
		return &uzum.ProductListPage{}, nil
	}
	return s.products, nil
}

func (s *stubUzumMarketingClient) GetFinanceOrders(_ context.Context, _ uzum.Credentials, _, _ int64) ([]uzum.FinanceOrderItem, error) {
	return s.orders, nil
}

func (s *stubUzumMarketingClient) GetFinanceExpenses(_ context.Context, _ uzum.Credentials, _, _ int64) ([]uzum.FinanceExpenseItem, error) {
	return s.expenses, nil
}

type stubUzumIntegrationSrc struct {
	integration *sellico.IntegrationFull
}

func (s *stubUzumIntegrationSrc) GetIntegration(_ context.Context, _, _ string) (*sellico.IntegrationFull, error) {
	return s.integration, nil
}

type stubUzumTokenProv struct{}

func (stubUzumTokenProv) Get(_ context.Context) (string, error) { return "svc-token", nil }

func TestUzumMarketingService_PromotionsAndDRRSummary(t *testing.T) {
	mechPrice := int64(20700)
	client := &stubUzumMarketingClient{
		products: &uzum.ProductListPage{
			TotalProductsAmount: 1,
			ProductList: []uzum.ProductItem{
				{
					ProductID:       2285163,
					Title:           "Kassa kirim lentasi",
					Price:           20910,
					Viewers:         282,
					Conversion:      10.99,
					ROI:             json.RawMessage(`"274.63"`),
					AuctionMember:   false,
					PromotionStatus: "PROMOTION_UNAVAILABLE",
					SKUList: []uzum.SKUItem{
						{
							SkuID:          8192046,
							SkuTitle:       "10-50x12",
							Price:          20910,
							QuantityActive: 12,
							SpecialOffer: &uzum.SpecialOffer{
								InOffer:           false,
								HasRecommendation: true,
								MechanicType:      "UZUM_PROMO",
								MechanicPrice:     &mechPrice,
								PromoName:         "Скидки недели",
								EndDate:           1799953140000,
							},
						},
					},
				},
			},
		},
		orders: []uzum.FinanceOrderItem{
			{
				OrderID:             1,
				ProductID:           2285163,
				Status:              "PROCESSING",
				Amount:              2,
				SellPrice:           50000,
				Commission:          5500,
				LogisticDeliveryFee: 10500,
				SellerProfit:        84000,
			},
			{
				OrderID:             2,
				ProductID:           2285163,
				Status:              "CANCELED",
				Amount:              0,
				AmountReturns:       1,
				SellPrice:           50000,
				Commission:          0,
				LogisticDeliveryFee: 0,
				SellerProfit:        0,
			},
		},
		expenses: []uzum.FinanceExpenseItem{
			{Source: "Logistika", Code: "logistics-volume", PaymentPrice: 10500, Type: "OUTCOME", Status: "CONFIRMED"},
			{Source: "Ombor", Code: "C000003", Name: "Saqlash xizmatlari", PaymentPrice: 14460, Type: "OUTCOME", Status: "CONFIRMED"},
			{Source: "Marketing", Code: "boost", Name: "Reklama boost", PaymentPrice: 5000, Type: "OUTCOME", Status: "CONFIRMED"},
		},
	}

	svc := NewUzumMarketingService(
		client,
		&stubUzumIntegrationSrc{integration: &sellico.IntegrationFull{
			ID:          "93",
			WorkspaceID: "ws-1",
			Type:        "Uzum",
			APIKey:      "key-uzum",
			ClientID:    "93581",
		}},
		stubUzumTokenProv{},
		zerolog.Nop(),
	)
	svc.now = func() time.Time { return time.Unix(1796900000, 0) }

	promos, err := svc.GetPromotions(context.Background(), "ws-1", "93")
	require.NoError(t, err)
	assert.Equal(t, int64(93581), promos.ShopID)
	assert.Equal(t, 1, promos.TotalSKUs)
	assert.Equal(t, 1, promos.RecommendedPromoCount)
	require.Len(t, promos.Items, 1)
	assert.Equal(t, "Скидки недели", promos.Items[0].PromoName)
	require.NotNil(t, promos.Items[0].ROIPercent)
	assert.InDelta(t, 274.63, *promos.Items[0].ROIPercent, 0.01)
	require.NotNil(t, promos.Items[0].DiscountDeltaUZS)
	assert.Equal(t, int64(210), *promos.Items[0].DiscountDeltaUZS)
	assert.False(t, promos.Capabilities.AdsCampaignBidControl)

	summary, err := svc.GetMarketingSummary(context.Background(), "ws-1", "93", 30)
	require.NoError(t, err)
	assert.Equal(t, int64(2), summary.UnitsSold)
	assert.Equal(t, int64(1), summary.UnitsReturned)
	assert.Equal(t, 100000.0, summary.RevenueUZS)
	assert.Equal(t, 5000.0, summary.MarketingSpendUZS)
	assert.Equal(t, 5.0, summary.DRRPercent)
	assert.Equal(t, 14460.0, summary.StorageSpendUZS)
	assert.Equal(t, 0.0, summary.OtherExpensesUZS)
}
