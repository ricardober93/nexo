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
	r.Get("/payments/{id}/routing", h.getRouting)
}

func (h *Handler) getRouting(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if err := h.authorizer.Allow(principal, string(identitydomain.ScopePaymentsRead)); err != nil {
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
		"provider_id": decision.ProviderID, "policy_id": decision.PolicyID,
		"policy_version": decision.PolicyVersion, "ranked": decision.Ranked,
		"excluded": decision.Excluded, "explanation": decision.Explanation,
	})
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{Status: status, Code: code, Title: title, Detail: detail})
}
