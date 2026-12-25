package ledgerhttp

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/ledger/application"
	"github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

const (
	minLimit = 1
	maxLimit = 100
)

// Handler exposes the ledger use cases over HTTP.
type Handler struct {
	service    *application.LedgerService
	logger     *slog.Logger
	authorizer identityapplication.Authorizer
}

// NewHandler builds the HTTP handler.
func NewHandler(service *application.LedgerService, logger *slog.Logger, authorizer identityapplication.Authorizer) *Handler {
	return &Handler{service: service, logger: logger, authorizer: authorizer}
}

// Register adds the ledger routes to the given router.
func (h *Handler) Register(r chi.Router) {
	r.Get("/ledger/entries", h.listEntries)
}

func (h *Handler) listEntries(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeLedgerRead) {
		return
	}
	if rejectTenantOverride(w, r, principal.TenantID) {
		return
	}

	query := r.URL.Query()
	limit := 0
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < minLimit || parsed > maxLimit {
			writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "limit must be an integer between 1 and 100")
			return
		}
		limit = parsed
	}
	from, ok := parseTimeParam(w, r, query.Get("from"), "from")
	if !ok {
		return
	}
	to, ok := parseTimeParam(w, r, query.Get("to"), "to")
	if !ok {
		return
	}

	page, err := h.service.ListEntries(r.Context(), application.ListEntriesQuery{
		TenantID:  principal.TenantID,
		AccountID: query.Get("account_id"),
		PaymentID: query.Get("payment_id"),
		SourceID:  query.Get("source_id"),
		From:      from,
		To:        to,
		Cursor:    query.Get("cursor"),
		Limit:     limit,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toEntriesPageResponse(page))
}

func parseTimeParam(w http.ResponseWriter, r *http.Request, raw, name string) (*time.Time, bool) {
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", name+" must be an RFC 3339 timestamp")
		return nil, false
	}
	utc := parsed.UTC()
	return &utc, true
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, application.ErrInvalidCursor):
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "cursor is invalid")
	case errors.Is(err, application.ErrInvalidPeriod):
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "from must not be after to")
	case errors.Is(err, domain.ErrInvalidArgument):
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
	default:
		h.logger.Error("unhandled_error",
			"request_id", httpserver.RequestIDFrom(r.Context()),
			"error", err,
		)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", "an unexpected error occurred")
	}
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, action identitydomain.Scope) bool {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return false
	}
	if h.authorizer == nil || h.authorizer.Allow(principal, string(action)) != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal is not allowed to perform this action")
		return false
	}
	return true
}

func rejectTenantOverride(w http.ResponseWriter, r *http.Request, principalTenantID string) bool {
	for _, value := range r.URL.Query()["tenant_id"] {
		if value != "" && value != principalTenantID {
			writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "tenant_id does not match the authenticated tenant")
			return true
		}
	}
	return false
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "missing or invalid credentials")
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{
		Status: status,
		Code:   code,
		Title:  title,
		Detail: detail,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
