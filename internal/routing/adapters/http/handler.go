// Package http exposes routing decision queries.
package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/problem"
	"github.com/ricardober93/nexo/internal/routing/application"
	"github.com/ricardober93/nexo/internal/routing/domain"
)

// Handler exposes routing use cases over HTTP.
type Handler struct {
	service    *application.RoutingService
	logger     *slog.Logger
	authorizer identityapplication.Authorizer
}

// NewHandler builds the routing HTTP handler.
func NewHandler(service *application.RoutingService, logger *slog.Logger, authorizer identityapplication.Authorizer) *Handler {
	return &Handler{service: service, logger: logger, authorizer: authorizer}
}

// Register adds routing routes.
func (h *Handler) Register(r chi.Router) {
	r.Get("/providers/health", h.providerHealth)
	r.Get("/payments/{id}/routing", h.getRouting)
	r.Get("/routing/policies", h.listPolicies)
	r.Post("/routing/policies", h.createPolicy)
	r.Post("/routing/policies/{id}/activate", h.activatePolicy)
	r.Patch("/routing/policies/{id}", h.editPolicy)
}

type createPolicyRequest struct {
	Strategy         *string   `json:"strategy"`
	AllowedProviders *[]string `json:"allowed_providers"`
	MinSuccessRate   *float64  `json:"min_success_rate"`
	MaxLatencyP95Ms  *int      `json:"max_latency_p95_ms"`
	CopyFrom         string    `json:"copy_from"`
}

type policyResponse struct {
	ID               string   `json:"id"`
	Version          int      `json:"version"`
	Status           string   `json:"status"`
	Strategy         string   `json:"strategy"`
	AllowedProviders []string `json:"allowed_providers"`
	MinSuccessRate   float64  `json:"min_success_rate"`
	MaxLatencyP95Ms  int      `json:"max_latency_p95_ms"`
	CreatedAt        string   `json:"created_at"`
	ActivatedAt      *string  `json:"activated_at,omitempty"`
}

func toPolicyResponse(p domain.Policy) policyResponse {
	resp := policyResponse{
		ID: p.ID, Version: p.Version, Status: string(p.Status), Strategy: string(p.Strategy),
		AllowedProviders: p.AllowedProviders, MinSuccessRate: p.MinSuccessRate,
		MaxLatencyP95Ms: p.MaxLatencyP95Ms, CreatedAt: p.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
	if p.ActivatedAt != nil {
		at := p.ActivatedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
		resp.ActivatedAt = &at
	}
	return resp
}

func (h *Handler) listPolicies(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRoutingRead)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	policies, err := h.service.ListPolicies(r.Context(), principal.TenantID, r.URL.Query().Get("status"))
	if err != nil {
		h.writeRoutingError(w, r, err)
		return
	}
	data := make([]policyResponse, 0, len(policies))
	for _, p := range policies {
		data = append(data, toPolicyResponse(p))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (h *Handler) createPolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRoutingWrite)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	var req createPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "invalid JSON body")
		return
	}
	var strategy *domain.Strategy
	if req.Strategy != nil {
		value := domain.Strategy(*req.Strategy)
		strategy = &value
	}
	policy, err := h.service.CreateDraft(r.Context(), application.CreatePolicyCommand{
		TenantID: principal.TenantID, Strategy: strategy,
		AllowedProviders: req.AllowedProviders, MinSuccessRate: req.MinSuccessRate,
		MaxLatencyP95Ms: req.MaxLatencyP95Ms, CopyFrom: req.CopyFrom,
	})
	if err != nil {
		h.writeRoutingError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(toPolicyResponse(policy))
}

func (h *Handler) activatePolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRoutingWrite)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	policy, err := h.service.Activate(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		h.writeRoutingError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(toPolicyResponse(policy))
}

func (h *Handler) editPolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRoutingWrite)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	var req createPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "invalid JSON body")
		return
	}
	var strategy *domain.Strategy
	if req.Strategy != nil {
		value := domain.Strategy(*req.Strategy)
		strategy = &value
	}
	policy, createdNew, err := h.service.EditPolicy(r.Context(), application.EditPolicyCommand{
		TenantID: principal.TenantID, PolicyID: chi.URLParam(r, "id"),
		Strategy: strategy, AllowedProviders: req.AllowedProviders,
		MinSuccessRate: req.MinSuccessRate, MaxLatencyP95Ms: req.MaxLatencyP95Ms,
	})
	if err != nil {
		h.writeRoutingError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if createdNew {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(toPolicyResponse(policy))
}

func (h *Handler) writeRoutingError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, application.ErrPolicyNotFound), errors.Is(err, application.ErrDecisionNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "the requested resource does not exist")
	case errors.Is(err, application.ErrPolicyConflict):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Policy conflict", err.Error())
	case errors.Is(err, domain.ErrInvalidArgument):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
	default:
		h.logger.Error("routing_request_failed", "error", err)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal error", "an unexpected error occurred")
	}
}

type providerHealthResponse struct {
	ProviderID       string  `json:"provider_id"`
	Healthy          bool    `json:"healthy"`
	BreakerState     string  `json:"breaker_state"`
	Reason           string  `json:"reason"`
	SuccessRate      float64 `json:"success_rate"`
	LatencyP95Ms     int     `json:"latency_p95_ms"`
	MetricsDefaulted bool    `json:"metrics_defaulted"`
}

func (h *Handler) providerHealth(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRoutingRead)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	health, err := h.service.ProviderHealth(r.Context(), principal.TenantID)
	if err != nil {
		h.writeRoutingError(w, r, err)
		return
	}
	data := make([]providerHealthResponse, 0, len(health))
	for _, item := range health {
		data = append(data, providerHealthResponse{
			ProviderID: item.ProviderID, Healthy: item.Healthy, BreakerState: item.BreakerState,
			Reason: item.Reason, SuccessRate: item.SuccessRate, LatencyP95Ms: item.LatencyP95Ms,
			MetricsDefaulted: item.MetricsDefaulted,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

func (h *Handler) getRouting(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRoutingRead)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	decision, err := h.service.DecisionForPayment(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, application.ErrDecisionNotFound) {
			writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "routing decision not found")
			return
		}
		if errors.Is(err, domain.ErrInvalidArgument) {
			writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
			return
		}
		h.logger.Error("routing_request_failed", "error", err)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal error", "an unexpected error occurred")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"operation": decision.Operation, "provider_id": decision.ProviderID,
		"policy_id": decision.PolicyID, "policy_version": decision.PolicyVersion,
		"ranked": decision.Ranked, "excluded": decision.Excluded,
		"explanation": decision.Explanation,
	})
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{Status: status, Code: code, Title: title, Detail: detail})
}
