// Package observability provides safe logging and redaction helpers so secrets,
// tokens and API keys never reach logs, traces or error responses.
package observability

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
)

// Redacted replaces sensitive values in logs, traces and error details.
const Redacted = "[REDACTED]"

var (
	bearerPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9\-._~+/]+=*`)
	apiKeyPattern = regexp.MustCompile(`nexo_sk_[A-Za-z0-9_-]+`)
	jwtPattern    = regexp.MustCompile(`eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
	queryPattern  = regexp.MustCompile(`(?i)\b(token|api[_-]?key|secret|password)=([^&\s]+)`)
)

// RedactString removes credentials and tokens from a free-form string.
func RedactString(s string) string {
	if s == "" {
		return s
	}
	s = bearerPattern.ReplaceAllString(s, "Bearer "+Redacted)
	s = apiKeyPattern.ReplaceAllString(s, Redacted)
	s = jwtPattern.ReplaceAllString(s, Redacted)
	s = queryPattern.ReplaceAllString(s, "$1="+Redacted)
	return s
}

// Redact walks strings, errors and common containers, redacting credential-like
// values while preserving the original shape for logging.
func Redact(v any) any {
	switch value := v.(type) {
	case nil:
		return nil
	case string:
		return RedactString(value)
	case []byte:
		return RedactString(string(value))
	case error:
		return RedactString(value.Error())
	case fmt.Stringer:
		return RedactString(value.String())
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			if SensitiveKey(key) {
				out[key] = Redacted
				continue
			}
			out[key] = Redact(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = Redact(item)
		}
		return out
	default:
		return value
	}
}

// SensitiveKey reports whether a header or field name can carry a secret.
func SensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	switch {
	case normalized == "authorization",
		normalized == "proxy-authorization",
		normalized == "x-api-key",
		normalized == "api-key",
		normalized == "apikey",
		normalized == "cookie",
		normalized == "set-cookie",
		normalized == "secret",
		normalized == "password",
		normalized == "token",
		strings.HasSuffix(normalized, "-token"),
		strings.HasSuffix(normalized, "-secret"),
		strings.HasSuffix(normalized, "-password"),
		strings.Contains(normalized, "api-key"):
		return true
	default:
		return false
	}
}

// RedactHeader returns the redacted value for a single header.
func RedactHeader(name, value string) string {
	if SensitiveKey(name) {
		return Redacted
	}
	return RedactString(value)
}

// RedactHeaders returns a copy of the headers with sensitive values redacted.
func RedactHeaders(headers http.Header) map[string]string {
	out := make(map[string]string, len(headers))
	for name, values := range headers {
		if SensitiveKey(name) {
			out[name] = Redacted
			continue
		}
		redacted := make([]string, 0, len(values))
		for _, value := range values {
			redacted = append(redacted, RedactString(value))
		}
		out[name] = strings.Join(redacted, ", ")
	}
	return out
}

// RedactAttr redacts a structured log attribute.
func RedactAttr(attr slog.Attr) slog.Attr {
	if attr.Key == "" && attr.Value.Kind() == slog.KindAny && attr.Value.Any() == nil {
		return attr
	}
	if SensitiveKey(attr.Key) {
		return slog.String(attr.Key, Redacted)
	}
	value := attr.Value.Resolve()
	switch value.Kind() {
	case slog.KindGroup:
		attrs := value.Group()
		redacted := make([]any, 0, len(attrs))
		for _, groupAttr := range attrs {
			redacted = append(redacted, RedactAttr(groupAttr))
		}
		return slog.Group(attr.Key, redacted...)
	case slog.KindString:
		return slog.String(attr.Key, RedactString(value.String()))
	case slog.KindAny:
		switch v := value.Any().(type) {
		case error:
			return slog.String(attr.Key, RedactString(v.Error()))
		case fmt.Stringer:
			return slog.String(attr.Key, RedactString(v.String()))
		}
	}
	return attr
}

// RedactAttrs redacts alternating key/value pairs as used by slog.
func RedactAttrs(args []any) []any {
	out := make([]any, 0, len(args))
	for i := 0; i < len(args); i += 2 {
		key, ok := args[i].(string)
		if !ok || i+1 >= len(args) {
			out = append(out, args[i])
			continue
		}
		value := args[i+1]
		if SensitiveKey(key) {
			out = append(out, key, Redacted)
			continue
		}
		switch v := value.(type) {
		case string:
			out = append(out, key, RedactString(v))
		case error:
			out = append(out, key, RedactString(v.Error()))
		default:
			out = append(out, key, value)
		}
	}
	return out
}

// NewRedactingHandler wraps a slog.Handler so every record and pre-attached
// attribute is redacted before it reaches the underlying sink.
func NewRedactingHandler(next slog.Handler) slog.Handler {
	return &redactingHandler{next: next}
}

type redactingHandler struct {
	next slog.Handler
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, record slog.Record) error {
	redacted := slog.NewRecord(record.Time, record.Level, RedactString(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		redacted.AddAttrs(RedactAttr(attr))
		return true
	})
	return h.next.Handle(ctx, redacted)
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		redacted = append(redacted, RedactAttr(attr))
	}
	return &redactingHandler{next: h.next.WithAttrs(redacted)}
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	return &redactingHandler{next: h.next.WithGroup(name)}
}
