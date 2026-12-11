package uzum

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestClient_GetProductsAndHeaders(t *testing.T) {
	var gotAuth, gotUA, gotLang, gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		gotLang = r.Header.Get("Accept-Language")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"productList": [{
				"productId": 55001,
				"title": "Термокружка 500 мл",
				"price": 149000,
				"skuList": [{
					"skuId": 99001,
					"skuTitle": "Черная",
					"price": 149000,
					"fullPrice": 199000,
					"quantityActive": 12,
					"specialOffer": {
						"inOffer": false,
						"hasRecommendation": true,
						"mechanicType": "UZUM_PROMO",
						"mechanicPrice": 139000,
						"promoName": "Скидки недели//Haftalik chegirmalar"
					}
				}]
			}],
			"totalProductsAmount": 1
		}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL).WithLimiter(rate.NewLimiter(rate.Inf, 1))
	page, err := client.GetProducts(context.Background(), Credentials{
		APIKey: "raw-uzum-token",
		ShopID: 93581,
	}, 0, 50)
	require.NoError(t, err)
	require.Equal(t, "raw-uzum-token", gotAuth)
	require.Equal(t, DefaultUserAgent, gotUA)
	require.Equal(t, "ru-RU", gotLang)
	require.Equal(t, "/v1/product/shop/93581", gotPath)
	require.Contains(t, gotQuery, "filter=ALL")
	require.Equal(t, int64(1), page.Total())
	require.Len(t, page.ProductList, 1)
	require.Equal(t, int64(55001), page.ProductList[0].ProductID)
	require.Len(t, page.ProductList[0].SKUList, 1)
	require.NotNil(t, page.ProductList[0].SKUList[0].SpecialOffer)
	require.NotNil(t, page.ProductList[0].SKUList[0].SpecialOffer.MechanicPrice)
	require.Equal(t, int64(139000), *page.ProductList[0].SKUList[0].SpecialOffer.MechanicPrice)
	require.Equal(t, "Скидки недели//Haftalik chegirmalar", page.ProductList[0].SKUList[0].SpecialOffer.EffectiveName())
}

func TestClient_SendPriceData_SuccessAndRetry429(t *testing.T) {
	var attempts atomic.Int32
	var gotReq SendPriceDataRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/product/93581/sendPriceData", r.URL.Path)
		require.Equal(t, "raw-uzum-token", r.Header.Get("Authorization"))

		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotReq))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewClient(srv.URL).WithLimiter(rate.NewLimiter(rate.Inf, 1))
	err := client.SendPriceData(context.Background(), Credentials{
		APIKey: "raw-uzum-token",
		ShopID: 93581,
	}, SendPriceDataRequest{
		ProductID: 55001,
		SKUList: []NewPriceSKU{
			{SkuID: 99001, SkuTitle: "Черная", SellPrice: 145000, FullPrice: 199000},
		},
	})
	require.NoError(t, err)
	require.Equal(t, int32(2), attempts.Load())
	require.Equal(t, int64(55001), gotReq.ProductID)
	require.Len(t, gotReq.SKUList, 1)
	require.Equal(t, int64(145000), gotReq.SKUList[0].SellPrice)
	require.Equal(t, int64(199000), gotReq.SKUList[0].FullPrice)
}

func TestValidateSendPriceData(t *testing.T) {
	err := ValidateSendPriceData(SendPriceDataRequest{
		ProductID: 55001,
		SKUList: []NewPriceSKU{
			{SkuID: 99001, SellPrice: 150000, FullPrice: 120000},
		},
	})
	require.ErrorIs(t, err, ErrInvalidInput)

	err = ValidateSendPriceData(SendPriceDataRequest{
		ProductID: 55001,
		SKUList: []NewPriceSKU{
			{SkuID: 99001, SellPrice: 0},
		},
	})
	require.ErrorIs(t, err, ErrInvalidInput)
}
