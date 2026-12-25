package observability_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

const (
	testBearerToken = "super-secret-bearer-token"
	testAPIKey      = "nexo_sk_abcdef0123456789_supersecretvalue"
	testJWT         = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhZG1pbiJ9.c2lnbmF0dXJl"
)

func TestRedactStringRedactsTokensAndSecrets(t *testing.T) {
	input := strings.Join([]string{
		"Authorization: Bearer " + testBearerToken,
		"X-API-Key: " + testAPIKey,
		"jwt=" + testJWT,
		"url?token=raw-token&api_key=raw-key",
	}, " ")
	got := observability.RedactString(input)
	for _, secret := range []string{testBearerToken, testAPIKey, testJWT, "raw-token", "raw-key"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redacted string still contains %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, observability.Redacted) {
		t.Fatalf("redacted string does not contain %q: %s", observability.Redacted, got)
	}
}

func TestRedactHeaders(t *testing.T) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+testBearerToken)
	headers.Set("X-API-Key", testAPIKey)
	headers.Set("X-Request-Id", "req-123")
	if got := observability.RedactHeader("Authorization", "Bearer "+testBearerToken); got != observability.Redacted {
		t.Fatalf("RedactHeader(Authorization) = %q", got)
	}
	if got := observability.RedactHeader("X-API-Key", testAPIKey); got != observability.Redacted {
		t.Fatalf("RedactHeader(X-API-Key) = %q", got)
	}
	if got := observability.RedactHeader("X-Request-Id", "req-123"); got != "req-123" {
		t.Fatalf("RedactHeader(X-Request-Id) = %q", got)
	}
	redacted := observability.RedactHeaders(headers)
	if redacted["Authorization"] != observability.Redacted || redacted["X-Api-Key"] != observability.Redacted {
		t.Fatalf("RedactHeaders = %+v", redacted)
	}
	if redacted["X-Request-Id"] != "req-123" {
		t.Fatalf("RedactHeaders lost safe header: %+v", redacted)
	}
}

func TestRedactingHandlerRedactsLogs(t *testing.T) {
	var buf bytes.Buffer
	base := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	logger := slog.New(observability.NewRedactingHandler(base)).With(
		"service", "test",
		"api_key", testAPIKey,
	)

	logger.Info("request_failed",
		"authorization", "Bearer "+testBearerToken,
		"x-api-key", testAPIKey,
		"token", testJWT,
		"error", errors.New("provider rejected Bearer "+testBearerToken+" using "+testAPIKey),
		slog.Group("headers", "authorization", "Bearer "+testBearerToken, "x-request-id", "req-1"),
	)

	output := buf.String()
	for _, secret := range []string{testBearerToken, testAPIKey, testJWT} {
		if strings.Contains(output, secret) {
			t.Fatalf("log output leaked %q: %s", secret, output)
		}
	}
	if !strings.Contains(output, observability.Redacted) {
		t.Fatalf("log output has no redaction marker: %s", output)
	}
	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatalf("log output is not JSON: %v\n%s", err, output)
	}
	if line["authorization"] != observability.Redacted || line["x-api-key"] != observability.Redacted {
		t.Fatalf("log attributes were not redacted: %+v", line)
	}
	if line["api_key"] != observability.Redacted {
		t.Fatalf("pre-attached attribute was not redacted: %+v", line)
	}
}

func TestProblemResponseRedactsTokens(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/payments?token=raw-token", nil)
	problem.Write(rec, req, problem.Problem{
		Status: http.StatusUnauthorized,
		Code:   "UNAUTHORIZED",
		Title:  "Unauthorized",
		Detail: "invalid token Bearer " + testBearerToken + " / " + testAPIKey + " / " + testJWT,
	})
	body := rec.Body.String()
	for _, secret := range []string{testBearerToken, testAPIKey, testJWT} {
		if strings.Contains(body, secret) {
			t.Fatalf("problem response leaked %q: %s", secret, body)
		}
	}
	if !strings.Contains(body, observability.Redacted) {
		t.Fatalf("problem response has no redaction marker: %s", body)
	}
}
