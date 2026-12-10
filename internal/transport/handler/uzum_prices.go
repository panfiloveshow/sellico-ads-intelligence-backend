package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/uzum"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/service"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/transport/dto"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/transport/middleware"
)

type uzumPriceServicer interface {
	ListPrices(ctx context.Context, workspaceRef, integrationID string, page, size int) (*service.UzumProductPricesPage, error)
	ApplyPrices(ctx context.Context, workspaceRef string, req service.ApplyUzumPriceRequest) (*service.ApplyUzumPriceReceipt, error)
}

type uzumMarketingServicer interface {
	GetPromotions(ctx context.Context, workspaceRef, integrationID string) (*service.UzumPromotionsReport, error)
	GetMarketingSummary(ctx context.Context, workspaceRef, integrationID string, days int) (*service.UzumMarketingSummary, error)
}

// UzumPriceHandler exposes direct Contour A Uzum OpenAPI price reads/writes and marketing/promo intelligence.
type UzumPriceHandler struct {
	svc          uzumPriceServicer
	marketingSvc uzumMarketingServicer
}

// NewUzumPriceHandler constructs a UzumPriceHandler.
func NewUzumPriceHandler(svc uzumPriceServicer) *UzumPriceHandler {
	return &UzumPriceHandler{svc: svc}
}

// WithMarketingService attaches the Uzum promotions & DRR analytics service.
func (h *UzumPriceHandler) WithMarketingService(svc uzumMarketingServicer) *UzumPriceHandler {
	h.marketingSvc = svc
	return h
}

// ListPrices handles GET /api/v1/workspaces/{workspaceID}/uzum/prices?integration_id=&page=&size=.
func (h *UzumPriceHandler) ListPrices(w http.ResponseWriter, r *http.Request) {
	if _, ok := middleware.WorkspaceIDFromContext(r.Context()); !ok {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "missing workspace id")
		return
	}
	if h == nil || h.svc == nil {
		dto.WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "uzum price service is not configured")
		return
	}

	integrationID := strings.TrimSpace(r.URL.Query().Get("integration_id"))
	if integrationID == "" {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "integration_id query parameter is required")
		return
	}

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 0 {
		page = 0
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	if size <= 0 || size > 100 {
		size = 50
	}

	workspaceRef, _ := middleware.WorkspaceRefFromContext(r.Context())
	result, err := h.svc.ListPrices(r.Context(), workspaceRef, integrationID, page, size)
	if err != nil {
		writeUzumPriceError(w, err)
		return
	}
	dto.WriteJSON(w, http.StatusOK, result)
}

// ApplyPrices handles POST /api/v1/workspaces/{workspaceID}/uzum/prices/apply.
func (h *UzumPriceHandler) ApplyPrices(w http.ResponseWriter, r *http.Request) {
	if _, ok := middleware.WorkspaceIDFromContext(r.Context()); !ok {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "missing workspace id")
		return
	}
	if h == nil || h.svc == nil {
		dto.WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "uzum price service is not configured")
		return
	}

	var req service.ApplyUzumPriceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "invalid json payload")
		return
	}

	workspaceRef, _ := middleware.WorkspaceRefFromContext(r.Context())
	receipt, err := h.svc.ApplyPrices(r.Context(), workspaceRef, req)
	if err != nil {
		writeUzumPriceError(w, err)
		return
	}
	dto.WriteJSON(w, http.StatusOK, receipt)
}

// GetPromotions handles GET /api/v1/uzum/promotions?integration_id=.
func (h *UzumPriceHandler) GetPromotions(w http.ResponseWriter, r *http.Request) {
	if _, ok := middleware.WorkspaceIDFromContext(r.Context()); !ok {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "missing workspace id")
		return
	}
	if h == nil || h.marketingSvc == nil {
		dto.WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "uzum marketing service is not configured")
		return
	}

	integrationID := strings.TrimSpace(r.URL.Query().Get("integration_id"))
	if integrationID == "" {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "integration_id query parameter is required")
		return
	}

	workspaceRef, _ := middleware.WorkspaceRefFromContext(r.Context())
	report, err := h.marketingSvc.GetPromotions(r.Context(), workspaceRef, integrationID)
	if err != nil {
		writeUzumPriceError(w, err)
		return
	}
	dto.WriteJSON(w, http.StatusOK, report)
}

// GetMarketingSummary handles GET /api/v1/uzum/marketing/summary?integration_id=&days=.
func (h *UzumPriceHandler) GetMarketingSummary(w http.ResponseWriter, r *http.Request) {
	if _, ok := middleware.WorkspaceIDFromContext(r.Context()); !ok {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "missing workspace id")
		return
	}
	if h == nil || h.marketingSvc == nil {
		dto.WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "uzum marketing service is not configured")
		return
	}

	integrationID := strings.TrimSpace(r.URL.Query().Get("integration_id"))
	if integrationID == "" {
		dto.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "integration_id query parameter is required")
		return
	}

	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 {
		days = 30
	}

	workspaceRef, _ := middleware.WorkspaceRefFromContext(r.Context())
	summary, err := h.marketingSvc.GetMarketingSummary(r.Context(), workspaceRef, integrationID, days)
	if err != nil {
		writeUzumPriceError(w, err)
		return
	}
	dto.WriteJSON(w, http.StatusOK, summary)
}

func writeUzumPriceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrUzumPriceValidation), errors.Is(err, service.ErrUzumMarginFloorBreach), errors.Is(err, uzum.ErrInvalidInput):
		dto.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	case errors.Is(err, service.ErrUzumIntegrationScope):
		dto.WriteError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, uzum.ErrUnauthorized):
		dto.WriteError(w, http.StatusBadGateway, "UZUM_UNAUTHORIZED", "Uzum Market отклонил API-ключ")
	case errors.Is(err, uzum.ErrRateLimited):
		dto.WriteError(w, http.StatusTooManyRequests, "UZUM_RATE_LIMITED", "Превышен лимит запросов Uzum OpenAPI")
	default:
		dto.WriteError(w, http.StatusBadGateway, "UZUM_API_ERROR", err.Error())
	}
}
