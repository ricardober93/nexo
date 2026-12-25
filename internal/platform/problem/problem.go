// Package problem writes RFC 9457 problem details responses.
package problem

import (
	"encoding/json"
	"net/http"
	"strings"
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

// Write serializes p as application/problem+json.
func Write(w http.ResponseWriter, r *http.Request, p Problem) {
	if p.Type == "" {
		p.Type = TypeFor(p.Code)
	}
	if p.Instance == "" && r != nil {
		p.Instance = r.URL.Path
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}
