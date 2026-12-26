// Package httpserver provides HTTP middlewares and logging for the API.
package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

type requestIDKey struct{}

// RequestIDFrom returns the request ID stored in the context.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// NewLogger builds a JSON slog logger for a service.
func NewLogger(level, service string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	var writer io.Writer = os.Stdout
	if logFile := strings.TrimSpace(os.Getenv("NEXO_LOG_FILE")); logFile != "" {
		if file, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			writer = io.MultiWriter(os.Stdout, file)
		}
	}
	var handler slog.Handler = slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: lvl})
	handler = observability.NewRedactingHandler(handler)
	return slog.New(observability.NewTraceContextHandler(handler)).With("service", service)
}

// RequestID reads X-Request-Id or generates one and stores it in the context.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

// Logging emits one structured log line per request without sensitive data.
func Logging(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			result := "success"
			errorClass := ""
			if rec.status >= 500 {
				result = "failure"
				errorClass = "SERVER_ERROR"
			} else if rec.status >= 400 {
				result = "failure"
				errorClass = "CLIENT_ERROR"
			}
			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", RequestIDFrom(r.Context()),
				"result", result,
			}
			if errorClass != "" {
				attrs = append(attrs, "error_class", errorClass)
			}
			if p, ok := auth.PrincipalFrom(r.Context()); ok {
				attrs = append(attrs, "tenant_id", p.TenantID)
			} else if info := observability.RequestInfoFrom(r.Context()); info != nil {
				if tenantID := info.TenantID(); tenantID != "" {
					attrs = append(attrs, "tenant_id", tenantID)
				}
			}
			logger.InfoContext(r.Context(), "http_request", attrs...)
		})
	}
}

// Recover converts a panic into an internal error problem response.
func Recover(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.ErrorContext(r.Context(), "panic_recovered",
						"request_id", RequestIDFrom(r.Context()),
						"panic", rec,
						"stack", string(debug.Stack()),
					)
					problem.Write(w, r, problem.Problem{
						Status: http.StatusInternalServerError,
						Code:   "INTERNAL_ERROR",
						Title:  "Internal server error",
						Detail: "an unexpected error occurred",
					})
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
