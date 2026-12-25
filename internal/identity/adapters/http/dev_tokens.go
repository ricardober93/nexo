package identityhttp

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	identityjwt "github.com/ricardober93/nexo/internal/identity/adapters/jwt"
)

// DevTokenHandler exposes the local development JWKS and token issuer. It is
// only registered when NEXO_AUTH_DEV_MODE is enabled.
type DevTokenHandler struct {
	issuer *identityjwt.DevIssuer
}

// NewDevTokenHandler builds the development token handler.
func NewDevTokenHandler(issuer *identityjwt.DevIssuer) *DevTokenHandler {
	return &DevTokenHandler{issuer: issuer}
}

// Register adds the dev JWKS and token routes.
func (h *DevTokenHandler) Register(r chi.Router) {
	r.Get("/.well-known/jwks.json", h.issuer.JWKSHandler().ServeHTTP)
	r.Post("/_dev/tokens", h.issue)
}

type devTokenRequest struct {
	TenantID         string   `json:"tenant_id"`
	Subject          string   `json:"subject"`
	MerchantID       string   `json:"merchant_id"`
	Roles            []string `json:"roles"`
	Scopes           []string `json:"scopes"`
	ExpiresInSeconds int      `json:"expires_in_seconds"`
}

type devTokenResponse struct {
	Token     string    `json:"token"`
	TokenType string    `json:"token_type"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (h *DevTokenHandler) issue(w http.ResponseWriter, r *http.Request) {
	var req devTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	if req.TenantID == "" || req.Subject == "" {
		writeProblem(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Validation failed", "tenant_id and subject are required")
		return
	}
	if len(req.Roles) == 0 {
		req.Roles = []string{"admin"}
	}
	ttl := time.Hour
	if req.ExpiresInSeconds > 0 {
		ttl = time.Duration(req.ExpiresInSeconds) * time.Second
	}
	expiresAt := time.Now().UTC().Add(ttl)
	token, err := h.issuer.Sign(identityjwt.SignClaims{
		Subject:    req.Subject,
		TenantID:   req.TenantID,
		MerchantID: req.MerchantID,
		Roles:      req.Roles,
		Scopes:     req.Scopes,
		ExpiresAt:  expiresAt,
	})
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", "could not issue development token")
		return
	}
	writeJSON(w, http.StatusOK, devTokenResponse{Token: token, TokenType: "Bearer", ExpiresAt: expiresAt})
}
