// Package identityhttp contains HTTP adapters for the identity module:
// authentication middleware, API key management and the local dev issuer.
package identityhttp

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

const bearerPrefix = "Bearer "

// Authenticator resolves operators from Bearer JWTs and merchants from
// X-API-Key headers, attaching the authenticated principal to the context.
type Authenticator struct {
	verifier identityapplication.TokenVerifier
	apiKeys  *identityapplication.APIKeyService
	logger   *slog.Logger
}

// NewAuthenticator builds the authentication middleware.
func NewAuthenticator(verifier identityapplication.TokenVerifier, apiKeys *identityapplication.APIKeyService, logger *slog.Logger) *Authenticator {
	return &Authenticator{verifier: verifier, apiKeys: apiKeys, logger: logger}
}

// Middleware authenticates every request.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var (
			principal identitydomain.Principal
			err       error
		)
		if rawKey := r.Header.Get("X-API-Key"); rawKey != "" {
			if a.apiKeys == nil {
				writeUnauthorized(w, r)
				return
			}
			principal, err = a.apiKeys.Authenticate(r.Context(), rawKey)
			if err != nil {
				if errors.Is(err, identityapplication.ErrInvalidAPIKey) || errors.Is(err, identityapplication.ErrAPIKeyNotFound) {
					writeUnauthorized(w, r)
					return
				}
				a.writeInternalError(w, r, err)
				return
			}
		} else {
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, bearerPrefix) {
				writeUnauthorized(w, r)
				return
			}
			rawToken := strings.TrimSpace(strings.TrimPrefix(header, bearerPrefix))
			if rawToken == "" || a.verifier == nil {
				writeUnauthorized(w, r)
				return
			}
			principal, err = a.verifier.Verify(r.Context(), rawToken)
			if err != nil {
				writeUnauthorized(w, r)
				return
			}
		}
		observability.SetTenantID(r.Context(), principal.TenantID)
		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), principal)))
	})
}

func (a *Authenticator) writeInternalError(w http.ResponseWriter, r *http.Request, err error) {
	if a.logger != nil {
		a.logger.ErrorContext(r.Context(), "authentication_error", "request_id", r.Header.Get("X-Request-Id"), "error", err)
	}
	problem.Write(w, r, problem.Problem{
		Status: http.StatusInternalServerError,
		Code:   "INTERNAL_ERROR",
		Title:  "Internal server error",
		Detail: "an unexpected error occurred",
	})
}

// RequireAction authorizes an action for the authenticated principal.
func RequireAction(authorizer identityapplication.Authorizer, action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal, ok := auth.PrincipalFrom(r.Context())
			if !ok {
				writeUnauthorized(w, r)
				return
			}
			if err := authorizer.Allow(principal, action); err != nil {
				writeForbidden(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request) {
	problem.Write(w, r, problem.Problem{
		Status: http.StatusUnauthorized,
		Code:   "UNAUTHORIZED",
		Title:  "Unauthorized",
		Detail: "missing or invalid credentials",
	})
}

func writeForbidden(w http.ResponseWriter, r *http.Request) {
	problem.Write(w, r, problem.Problem{
		Status: http.StatusForbidden,
		Code:   "FORBIDDEN",
		Title:  "Forbidden",
		Detail: "the authenticated principal is not allowed to perform this action",
	})
}
