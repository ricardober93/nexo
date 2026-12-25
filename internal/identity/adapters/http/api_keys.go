package identityhttp

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

const maxBodyBytes = 1 << 20

// APIKeyHandler exposes admin-only API key management.
type APIKeyHandler struct {
	service    *identityapplication.APIKeyService
	authorizer identityapplication.Authorizer
	logger     *slog.Logger
}

// NewAPIKeyHandler builds the API key handler.
func NewAPIKeyHandler(service *identityapplication.APIKeyService, authorizer identityapplication.Authorizer, logger *slog.Logger) *APIKeyHandler {
	return &APIKeyHandler{service: service, authorizer: authorizer, logger: logger}
}

// Register adds the API key routes to the given router.
func (h *APIKeyHandler) Register(r chi.Router) {
	r.With(RequireAction(h.authorizer, identitydomain.ActionManageAPIKeys)).Get("/api-keys", h.list)
	r.With(RequireAction(h.authorizer, identitydomain.ActionManageAPIKeys)).Post("/api-keys", h.create)
	r.With(RequireAction(h.authorizer, identitydomain.ActionManageAPIKeys)).Delete("/api-keys/{id}", h.revoke)
}

type createAPIKeyRequest struct {
	TenantID   string   `json:"tenant_id,omitempty"`
	MerchantID string   `json:"merchant_id"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes"`
}

type apiKeyDTO struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	MerchantID string     `json:"merchant_id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type apiKeyResponse struct {
	APIKey apiKeyDTO `json:"api_key"`
	Secret string    `json:"secret"`
}

type apiKeysListResponse struct {
	Data []apiKeyDTO `json:"data"`
}

func (h *APIKeyHandler) list(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}
	keys, err := h.service.List(r.Context(), principal.TenantID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out := make([]apiKeyDTO, 0, len(keys))
	for _, key := range keys {
		out = append(out, toAPIKeyDTO(key))
	}
	writeJSON(w, http.StatusOK, apiKeysListResponse{Data: out})
}

func (h *APIKeyHandler) create(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	var req createAPIKeyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	if rejectTenantOverride(w, r, principal.TenantID, req.TenantID) {
		return
	}
	scopes := make([]identitydomain.Scope, 0, len(req.Scopes))
	for _, raw := range req.Scopes {
		scopes = append(scopes, identitydomain.Scope(raw))
	}
	key, secret, err := h.service.Create(r.Context(), identityapplication.CreateAPIKeyCommand{
		TenantID:   principal.TenantID,
		MerchantID: req.MerchantID,
		Name:       req.Name,
		Scopes:     scopes,
		Actor:      principal.Subject,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, apiKeyResponse{APIKey: toAPIKeyDTO(key), Secret: secret})
}

func (h *APIKeyHandler) revoke(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}
	if err := h.service.Revoke(r.Context(), principal.TenantID, chi.URLParam(r, "id"), principal.Subject); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *APIKeyHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identityapplication.ErrAPIKeyNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "the requested resource does not exist")
	case errors.Is(err, identityapplication.ErrMerchantNotFound):
		writeProblem(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Validation failed", "merchant does not exist for this tenant")
	case errors.Is(err, identityapplication.ErrInvalidArgument):
		writeProblem(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Validation failed", err.Error())
	default:
		if h.logger != nil {
			h.logger.Error("unhandled_error", "error", err)
		}
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", "an unexpected error occurred")
	}
}

func toAPIKeyDTO(key identitydomain.APIKey) apiKeyDTO {
	scopes := make([]string, 0, len(key.Scopes))
	for _, scope := range key.Scopes {
		scopes = append(scopes, string(scope))
	}
	return apiKeyDTO{
		ID:         key.ID,
		TenantID:   key.TenantID,
		MerchantID: key.MerchantID,
		Name:       key.Name,
		Scopes:     scopes,
		Prefix:     key.Prefix,
		CreatedAt:  key.CreatedAt.UTC(),
		RevokedAt:  key.RevokedAt,
		LastUsedAt: key.LastUsedAt,
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{
		Status: status,
		Code:   code,
		Title:  title,
		Detail: detail,
	})
}

// rejectTenantOverride refuses requests that try to select a tenant through
// the body or query string. The scope always comes from the authenticated
// principal.
func rejectTenantOverride(w http.ResponseWriter, r *http.Request, principalTenantID, bodyTenantID string) bool {
	if bodyTenantID != "" && bodyTenantID != principalTenantID {
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "tenant_id does not match the authenticated tenant")
		return true
	}
	for _, value := range r.URL.Query()["tenant_id"] {
		if value != "" && value != principalTenantID {
			writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "tenant_id does not match the authenticated tenant")
			return true
		}
	}
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is required")
		}
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}
