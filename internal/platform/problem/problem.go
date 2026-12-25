// Package problem writes RFC 9457 problem details responses.
package problem

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ricardober93/nexo/internal/platform/observability"
)

const typeBase = "https://nexo.dev/problems/"

// Problem is an RFC 9457 problem details object with a stable machine code.
type Problem struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
	Code     string `json:"code"`
}

// TypeFor returns the problem type URI for a machine code.
func TypeFor(code string) string {
	return typeBase + strings.ToLower(strings.ReplaceAll(code, "_", "-"))
}

// Write serializes p as application/problem+json, redacting any credential or
// token that could have slipped into the title, detail or instance.
func Write(w http.ResponseWriter, r *http.Request, p Problem) {
	if p.Type == "" {
		p.Type = TypeFor(p.Code)
	}
	if p.Instance == "" && r != nil {
		p.Instance = r.URL.Path
	}
	p.Title = observability.RedactString(p.Title)
	p.Detail = observability.RedactString(p.Detail)
	p.Instance = observability.RedactString(p.Instance)
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}
