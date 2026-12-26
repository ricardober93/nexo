// Package http contains the HTTP adapter for the reconciliation module.
package http

import (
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
	"github.com/ricardober93/nexo/internal/reconciliation/application"
	"github.com/ricardober93/nexo/internal/reconciliation/domain"
)

const maxBodyBytes = 1 << 20

// Handler exposes reconciliation use cases over HTTP.
type Handler struct {
	service    *application.ReconciliationService
	logger     *slog.Logger
	authorizer identityapplication.Authorizer
}

// NewHandler builds the reconciliation HTTP handler.
func NewHandler(service *application.ReconciliationService, logger *slog.Logger, authorizer identityapplication.Authorizer) *Handler {
	return &Handler{service: service, logger: logger, authorizer: authorizer}
}

// Register adds reconciliation routes to the router.
func (h *Handler) Register(r chi.Router) {
	r.Post("/reconciliation/runs", h.startRun)
	r.Get("/reconciliation/runs", h.listRuns)
	r.Get("/reconciliation/runs/{id}", h.getRun)
	r.Get("/reconciliation/discrepancies", h.listDiscrepancies)
	r.Post("/reconciliation/discrepancies/{id}/resolve", h.resolveDiscrepancy)
}

type resolveDiscrepancyRequest struct {
	Resolution string `json:"resolution"`
	Reason     string `json:"reason"`
}

type startRunRequest struct {
	ProviderID  string    `json:"provider_id"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
}

type runResponse struct {
	ID               string     `json:"id"`
	ProviderID       string     `json:"provider_id"`
	PeriodStart      time.Time  `json:"period_start"`
	PeriodEnd        time.Time  `json:"period_end"`
	Status           string     `json:"status"`
	Checked          int        `json:"checked"`
	Matched          int        `json:"matched"`
	DiscrepancyCount int        `json:"discrepancy_count"`
	Error            string     `json:"error,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
}

type discrepancyResponse struct {
	ID          string     `json:"id"`
	RunID       string     `json:"run_id"`
	ProviderID  string     `json:"provider_id"`
	PaymentID   string     `json:"payment_id,omitempty"`
	ExternalRef string     `json:"external_ref"`
	InternalRef string     `json:"internal_ref"`
	Type        string     `json:"type"`
	Status      string     `json:"status"`
	Resolution  string     `json:"resolution,omitempty"`
	ResolvedBy  string     `json:"resolved_by,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ResolvedAt  *time.Time `json:"resolved_at,omitempty"`
}

type discrepanciesPageResponse struct {
	Data       []discrepancyResponse `json:"data"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

type runsPageResponse struct {
	Data       []runResponse `json:"data"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeReconciliationRead) {
		return
	}
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	from, ok := parseTimeQuery(w, r, "from")
	if !ok {
		return
	}
	to, ok := parseTimeQuery(w, r, "to")
	if !ok {
		return
	}
	page, err := h.service.ListRuns(r.Context(), application.ListRunsQuery{
		TenantID:   principal.TenantID,
		ProviderID: r.URL.Query().Get("provider_id"),
		Status:     r.URL.Query().Get("status"),
		From:       from,
		To:         to,
		Cursor:     r.URL.Query().Get("cursor"),
		Limit:      limit,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	data := make([]runResponse, 0, len(page.Data))
	for _, run := range page.Data {
		data = append(data, toRunResponse(run))
	}
	writeJSON(w, http.StatusOK, runsPageResponse{Data: data, NextCursor: page.NextCursor})
}

func (h *Handler) startRun(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeReconciliationWrite) {
		return
	}
	var req startRunRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	run, err := h.service.StartRun(r.Context(), application.StartRunCommand{
		TenantID:    principal.TenantID,
		ProviderID:  req.ProviderID,
		PeriodStart: req.PeriodStart,
		PeriodEnd:   req.PeriodEnd,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/reconciliation/runs/"+run.ID)
	writeJSON(w, http.StatusAccepted, toRunResponse(run))
}

func (h *Handler) getRun(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeReconciliationRead) {
		return
	}
	run, err := h.service.GetRun(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRunResponse(run))
}

func (h *Handler) listDiscrepancies(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeReconciliationRead) {
		return
	}
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	from, ok := parseTimeQuery(w, r, "from")
	if !ok {
		return
	}
	to, ok := parseTimeQuery(w, r, "to")
	if !ok {
		return
	}
	page, err := h.service.ListDiscrepancies(r.Context(), application.ListDiscrepanciesQuery{
		TenantID:   principal.TenantID,
		RunID:      r.URL.Query().Get("run_id"),
		ProviderID: r.URL.Query().Get("provider_id"),
		Type:       r.URL.Query().Get("type"),
		Status:     r.URL.Query().Get("status"),
		From:       from,
		To:         to,
		Cursor:     r.URL.Query().Get("cursor"),
		Limit:      limit,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	data := make([]discrepancyResponse, 0, len(page.Data))
	for _, d := range page.Data {
		data = append(data, toDiscrepancyResponse(d))
	}
	writeJSON(w, http.StatusOK, discrepanciesPageResponse{Data: data, NextCursor: page.NextCursor})
}

func (h *Handler) resolveDiscrepancy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "authentication is required")
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeReconciliationWrite) {
		return
	}
	var req resolveDiscrepancyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	discrepancy, err := h.service.ResolveDiscrepancy(r.Context(), application.ResolveDiscrepancyCommand{
		TenantID:      principal.TenantID,
		DiscrepancyID: chi.URLParam(r, "id"),
		Actor:         principal.Subject,
		Resolution:    req.Resolution,
		Reason:        req.Reason,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toDiscrepancyResponse(discrepancy))
}

func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 0, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 1 || parsed > 100 {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "limit must be an integer between 1 and 100")
		return 0, false
	}
	return parsed, true
}

func parseTimeQuery(w http.ResponseWriter, r *http.Request, name string) (*time.Time, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", name+" must be an RFC3339 timestamp")
		return nil, false
	}
	utc := parsed.UTC()
	return &utc, true
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, scope identitydomain.Scope) bool {
	principal, _ := auth.PrincipalFrom(r.Context())
	if err := h.authorizer.Allow(principal, string(scope)); err != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal lacks the required permission")
		return false
	}
	return true
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, application.ErrRunNotFound), errors.Is(err, application.ErrDiscrepancyNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "the requested resource does not exist")
	case errors.Is(err, application.ErrDiscrepancyConflict):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Discrepancy conflict", err.Error())
	case errors.Is(err, application.ErrInvalidCursor):
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "cursor is invalid")
	case errors.Is(err, domain.ErrInvalidArgument):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
	default:
		h.logger.Error("reconciliation_request_failed", "error", err)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal error", "an unexpected error occurred")
	}
}

func decodeJSON(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid JSON body")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("body must contain a single JSON object")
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

func toRunResponse(run domain.Run) runResponse {
	return runResponse{
		ID:               run.ID,
		ProviderID:       run.ProviderID,
		PeriodStart:      run.PeriodStart.UTC(),
		PeriodEnd:        run.PeriodEnd.UTC(),
		Status:           string(run.Status),
		Checked:          run.Checked,
		Matched:          run.Matched,
		DiscrepancyCount: run.DiscrepancyCount,
		Error:            run.Error,
		CreatedAt:        run.CreatedAt.UTC(),
		StartedAt:        run.StartedAt,
		FinishedAt:       run.FinishedAt,
	}
}

func toDiscrepancyResponse(d domain.Discrepancy) discrepancyResponse {
	return discrepancyResponse{
		ID:          d.ID,
		RunID:       d.RunID,
		ProviderID:  d.ProviderID,
		PaymentID:   d.PaymentID,
		ExternalRef: d.ExternalRef,
		InternalRef: d.InternalRef,
		Type:        string(d.Type),
		Status:      string(d.Status),
		Resolution:  d.Resolution,
		ResolvedBy:  d.ResolvedBy,
		Reason:      d.Reason,
		CreatedAt:   d.CreatedAt.UTC(),
		ResolvedAt:  d.ResolvedAt,
	}
}
