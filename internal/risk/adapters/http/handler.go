// Package http exposes the versioned risk policy API.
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
	"github.com/ricardober93/nexo/internal/risk/application"
	"github.com/ricardober93/nexo/internal/risk/domain"
)

// Handler exposes risk policy use cases over HTTP.
type Handler struct {
	service    *application.RiskService
	logger     *slog.Logger
	authorizer identityapplication.Authorizer
}

// NewHandler builds the risk HTTP handler.
func NewHandler(service *application.RiskService, logger *slog.Logger, authorizer identityapplication.Authorizer) *Handler {
	return &Handler{service: service, logger: logger, authorizer: authorizer}
}

// Register adds the risk policy routes.
func (h *Handler) Register(r chi.Router) {
	r.Get("/risk/policies", h.listPolicies)
	r.Post("/risk/policies", h.createPolicy)
	r.Post("/risk/policies/{id}/activate", h.activatePolicy)
}

type createPolicyRequest struct {
	Rules    []domain.Rule `json:"rules"`
	CopyFrom string        `json:"copy_from"`
}

type policyResponse struct {
	ID          string        `json:"id"`
	Version     int           `json:"version"`
	Status      string        `json:"status"`
	Rules       []domain.Rule `json:"rules"`
	CreatedAt   string        `json:"created_at"`
	ActivatedAt *string       `json:"activated_at,omitempty"`
}

func toPolicyResponse(p domain.Policy) policyResponse {
	rules := p.Rules
	if rules == nil {
		rules = []domain.Rule{}
	}
	resp := policyResponse{
		ID: p.ID, Version: p.Version, Status: string(p.Status), Rules: rules,
		CreatedAt: p.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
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
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRiskRead)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	policies, err := h.service.Policies(r.Context(), principal.TenantID, r.URL.Query().Get("status"))
	if err != nil {
		h.writeRiskError(w, r, err)
		return
	}
	data := make([]policyResponse, 0, len(policies))
	for _, policy := range policies {
		data = append(data, toPolicyResponse(policy))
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
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRiskWrite)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	var req createPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "invalid JSON body")
		return
	}
	policy, err := h.service.CreateDraft(r.Context(), application.CreateRiskPolicyCommand{
		TenantID: principal.TenantID, Rules: req.Rules, CopyFrom: req.CopyFrom,
	})
	if err != nil {
		h.writeRiskError(w, r, err)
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
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopeRiskWrite)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return
	}
	policy, err := h.service.Activate(r.Context(), principal.TenantID, chi.URLParam(r, "id"), principal.Subject)
	if err != nil {
		h.writeRiskError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(toPolicyResponse(policy))
}

func (h *Handler) writeRiskError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, application.ErrPolicyNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "risk policy not found")
	case errors.Is(err, application.ErrPolicyConflict):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Risk policy conflict", err.Error())
	case errors.Is(err, domain.ErrInvalidArgument):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
	default:
		h.logger.Error("risk_request_failed", "error", err)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal error", "an unexpected error occurred")
	}
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{Status: status, Code: code, Title: title, Detail: detail})
}
