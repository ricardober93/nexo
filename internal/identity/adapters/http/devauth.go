// Package identityhttp contains HTTP adapters for the identity module. In this
// phase it only provides the development token used by the sandbox.
package identityhttp

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

const bearerPrefix = "Bearer "

// DevAuth authenticates requests with a static bearer token and attaches a
// development principal for the configured tenant. It is replaced by OIDC/JWT
// and API keys in the multi-tenant-security change.
func DevAuth(token, tenantID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, bearerPrefix) {
				writeUnauthorized(w, r)
				return
			}
			provided := strings.TrimPrefix(header, bearerPrefix)
			if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
				writeUnauthorized(w, r)
				return
			}

			principal := auth.Principal{
				TenantID:   tenantID,
				Subject:    "dev",
				AuthMethod: "dev_token",
			}
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), principal)))
		})
	}
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request) {
	problem.Write(w, r, problem.Problem{
		Status: http.StatusUnauthorized,
		Code:   "UNAUTHORIZED",
		Title:  "Unauthorized",
		Detail: "missing or invalid bearer token",
	})
}
