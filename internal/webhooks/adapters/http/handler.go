// Package http exposes webhook management endpoints.
package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/problem"
	"github.com/ricardober93/nexo/internal/webhooks/application"
	"github.com/ricardober93/nexo/internal/webhooks/domain"
)

// Handler exposes webhook use cases.
type Handler struct {
	service    *application.WebhookService
	logger     *slog.Logger
	authorizer identityapplication.Authorizer
}

// NewHandler builds the webhook HTTP handler.
func NewHandler(service *application.WebhookService, logger *slog.Logger, authorizer identityapplication.Authorizer) *Handler {
	return &Handler{service: service, logger: logger, authorizer: authorizer}
}

// MetricsText returns webhook metrics for the /metrics endpoint.
func (h *Handler) MetricsText(ctx context.Context) (string, error) {
	return h.service.MetricsText(ctx)
}

// Register adds webhook routes under /v1.
func (h *Handler) Register(r chi.Router) {
	r.Post("/webhooks/endpoints", h.register)
	r.Get("/webhooks/endpoints", h.listEndpoints)
	r.Delete("/webhooks/endpoints/{id}", h.deleteEndpoint)
	r.Get("/webhooks/deliveries", h.listDeliveries)
	r.Post("/webhooks/deliveries/{id}/replay", h.replayDelivery)
}

type replayRequest struct {
	Reason string `json:"reason"`
}

type registerRequest struct {
	URL        string   `json:"url"`
	EventTypes []string `json:"event_types"`
}

type endpointResponse struct {
	ID         string    `json:"id"`
	MerchantID string    `json:"merchant_id"`
	URL        string    `json:"url"`
	EventTypes []string  `json:"event_types"`
	Active     bool      `json:"active"`
	CreatedAt  time.Time `json:"created_at"`
}

type registerResponse struct {
	Endpoint endpointResponse `json:"endpoint"`
	Secret   string           `json:"secret"`
}

type deliveryResponse struct {
	ID             string     `json:"id"`
	EndpointID     string     `json:"endpoint_id"`
	EventID        string     `json:"event_id"`
	EventType      string     `json:"event_type"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempts"`
	NextAttemptAt  time.Time  `json:"next_attempt_at"`
	LastStatusCode int        `json:"last_status_code"`
	LastError      string     `json:"last_error,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, principal) {
		return
	}
	var req registerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	endpoint, secret, err := h.service.RegisterEndpoint(r.Context(), application.RegisterEndpointCommand{
		TenantID: principal.TenantID, MerchantID: principal.MerchantID, URL: req.URL, EventTypes: req.EventTypes,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, registerResponse{Endpoint: toEndpointResponse(endpoint), Secret: secret})
}

func (h *Handler) listEndpoints(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, principal) {
		return
	}
	endpoints, err := h.service.ListEndpoints(r.Context(), principal.TenantID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	data := make([]endpointResponse, 0, len(endpoints))
	for _, e := range endpoints {
		data = append(data, toEndpointResponse(e))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (h *Handler) deleteEndpoint(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, principal) {
		return
	}
	if err := h.service.DeleteEndpoint(r.Context(), principal.TenantID, chi.URLParam(r, "id")); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listDeliveries(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, principal) {
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "limit must be an integer between 1 and 100")
			return
		}
		limit = parsed
	}
	page, err := h.service.ListDeliveries(r.Context(), application.ListDeliveriesQuery{
		TenantID: principal.TenantID, EndpointID: r.URL.Query().Get("endpoint_id"),
		Status: r.URL.Query().Get("status"), Cursor: r.URL.Query().Get("cursor"), Limit: limit,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	data := make([]deliveryResponse, 0, len(page.Data))
	for _, d := range page.Data {
		data = append(data, deliveryResponse{
			ID: d.ID, EndpointID: d.EndpointID, EventID: d.EventID, EventType: d.EventType,
			Status: string(d.Status), Attempts: d.Attempts, NextAttemptAt: d.NextAttemptAt.UTC(),
			LastStatusCode: d.LastStatusCode, LastError: d.LastError, CreatedAt: d.CreatedAt.UTC(), DeliveredAt: d.DeliveredAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "next_cursor": page.NextCursor})
}

func (h *Handler) replayDelivery(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, principal) {
		return
	}
	var req replayRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	delivery, err := h.service.ReplayDelivery(r.Context(), principal.TenantID, chi.URLParam(r, "id"), principal.Subject, req.Reason)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, deliveryResponse{
		ID: delivery.ID, EndpointID: delivery.EndpointID, EventID: delivery.EventID, EventType: delivery.EventType,
		Status: string(delivery.Status), Attempts: delivery.Attempts, NextAttemptAt: delivery.NextAttemptAt.UTC(),
		LastStatusCode: delivery.LastStatusCode, LastError: delivery.LastError, CreatedAt: delivery.CreatedAt.UTC(), DeliveredAt: delivery.DeliveredAt,
	})
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, principal identitydomain.Principal) bool {
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeWebhooksWrite)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return false
	}
	return true
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, application.ErrEndpointNotFound), errors.Is(err, application.ErrDeliveryNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "webhook resource not found")
	case errors.Is(err, application.ErrDestination):
		writeProblem(w, r, http.StatusUnprocessableEntity, "DESTINATION_NOT_ALLOWED", "Destination not allowed", err.Error())
	case errors.Is(err, application.ErrInvalidCursor):
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "cursor is invalid")
	case errors.Is(err, domain.ErrInvalidArgument):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
	default:
		h.logger.Error("webhook_request_failed", "error", err)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal error", "an unexpected error occurred")
	}
}

func decodeJSON(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid JSON body")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{Status: status, Code: code, Title: title, Detail: detail})
}

func toEndpointResponse(e domain.Endpoint) endpointResponse {
	return endpointResponse{ID: e.ID, MerchantID: e.MerchantID, URL: e.URL, EventTypes: e.EventTypes, Active: e.Active, CreatedAt: e.CreatedAt.UTC()}
}
