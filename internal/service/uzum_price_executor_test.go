package service

import (
	"context"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/sellico"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/uzum"
)

type fakeUzumPriceClient struct {
	shopID   int64
	page     *uzum.ProductListPage
	lastSent *uzum.SendPriceDataRequest
	sendErr  error
}

func (f *fakeUzumPriceClient) ResolveShopID(_ context.Context, creds uzum.Credentials) (int64, error) {
	if creds.ShopID > 0 {
		return creds.ShopID, nil
	}
	return f.shopID, nil
}

func (f *fakeUzumPriceClient) GetProducts(_ context.Context, _ uzum.Credentials, _, _ int) (*uzum.ProductListPage, error) {
	return f.page, nil
}

func (f *fakeUzumPriceClient) SendPriceData(_ context.Context, _ uzum.Credentials, req uzum.SendPriceDataRequest) error {
	f.lastSent = &req
	return f.sendErr
}

type fakeUzumIntegrationSource struct {
	integration *sellico.IntegrationFull
}

func (f *fakeUzumIntegrationSource) GetIntegration(_ context.Context, _, _ string) (*sellico.IntegrationFull, error) {
	return f.integration, nil
}

type fakeUzumTokenProvider struct{}

func (fakeUzumTokenProvider) Get(_ context.Context) (string, error) {
	return "service-token", nil
}

func TestUzumPriceExecutor_ApplyPrices_MarginFloorGuard(t *testing.T) {
	client := &fakeUzumPriceClient{shopID: 93581}
	exec := NewUzumPriceExecutor(client, nil, nil, zerolog.Nop())

	floor := int64(140000)
	_, err := exec.ApplyPricesWithCredentials(context.Background(), uzum.Credentials{
		APIKey: "uzum-key",
		ShopID: 93581,
	}, ApplyUzumPriceRequest{
		IntegrationID: "77",
		ProductID:     55001,
		Items: []UzumPriceUpdateItem{
			{SkuID: 99001, SellPrice: 135000, FullPrice: 180000, MinPriceUZS: &floor},
		},
	})
	require.ErrorIs(t, err, ErrUzumMarginFloorBreach)
	require.Nil(t, client.lastSent)
}

func TestUzumPriceExecutor_ApplyPrices_SuccessAndScopeCheck(t *testing.T) {
	client := &fakeUzumPriceClient{shopID: 93581}
	source := &fakeUzumIntegrationSource{
		integration: &sellico.IntegrationFull{
			ID:          "77",
			WorkspaceID: "12",
			Type:        "UZUM",
			APIKey:      "uzum-key",
			ClientID:    "93581",
		},
	}
	exec := NewUzumPriceExecutor(client, source, fakeUzumTokenProvider{}, zerolog.Nop())

	// Cross-workspace access must be blocked.
	_, err := exec.ApplyPrices(context.Background(), "999", ApplyUzumPriceRequest{
		IntegrationID: "77",
		ProductID:     55001,
		Items:         []UzumPriceUpdateItem{{SkuID: 99001, SellPrice: 150000, FullPrice: 199000}},
	})
	require.ErrorIs(t, err, ErrUzumIntegrationScope)

	// Matching workspace succeeds and posts exact UZS values.
	receipt, err := exec.ApplyPrices(context.Background(), "12", ApplyUzumPriceRequest{
		IntegrationID: "77",
		ProductID:     55001,
		Items:         []UzumPriceUpdateItem{{SkuID: 99001, SkuTitle: "Черная", SellPrice: 150000, FullPrice: 199000}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(93581), receipt.ShopID)
	require.Equal(t, "UZS", receipt.Currency)
	require.Equal(t, "applied", receipt.Status)
	require.NotNil(t, client.lastSent)
	require.Equal(t, int64(150000), client.lastSent.SKUList[0].SellPrice)
}

func TestUzumPriceExecutor_ListPrices_ExtractsSkuSpecialOfferAndTotal(t *testing.T) {
	mech := int64(20700)
	client := &fakeUzumPriceClient{
		shopID: 93581,
		page: &uzum.ProductListPage{
			TotalProductsAmount: 42,
			ProductList: []uzum.ProductItem{
				{
					ProductID: 2285163,
					Title:     "Kassa kirim lentasi 57 mm",
					Price:     20910,
					SKUList: []uzum.SKUItem{
						{
							SkuID:          8192046,
							SkuTitle:       "10-50x12",
							Price:          20910,
							QuantityActive: 1,
							SpecialOffer: &uzum.SpecialOffer{
								MechanicPrice: &mech,
								PromoName:     "Скидки недели//Haftalik chegirmalar",
							},
						},
					},
				},
			},
		},
	}

	exec := NewUzumPriceExecutor(client, nil, nil, zerolog.Nop())
	res, err := exec.ListPricesWithCredentials(context.Background(), uzum.Credentials{
		APIKey: "uzum-key",
		ShopID: 93581,
	}, 0, 50)
	require.NoError(t, err)
	require.Equal(t, int64(42), res.Total)
	require.Len(t, res.Items, 1)
	require.NotNil(t, res.Items[0].MechanicPriceUZS)
	require.Equal(t, int64(20700), *res.Items[0].MechanicPriceUZS)
	require.Equal(t, "Скидки недели//Haftalik chegirmalar", res.Items[0].SpecialOfferName)
	require.NotNil(t, res.Items[0].SKUs[0].MechanicPriceUZS)
	require.Equal(t, int64(20700), *res.Items[0].SKUs[0].MechanicPriceUZS)
}
