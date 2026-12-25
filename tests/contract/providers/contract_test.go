package providers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/providers/adapters/simulator"
	"github.com/ricardober93/nexo/migrations"
)

var (
	simulatorBaseURL string
	httpClient       = &http.Client{Timeout: 10 * time.Second}
)

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	ctx := context.Background()

	container, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("nexo"),
		tcpostgres.WithUsername("nexo"),
		tcpostgres.WithPassword("nexo"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(120*time.Second),
		),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start postgres container:", err)
		return 1
	}
	defer func() { _ = container.Terminate(ctx) }()

	dbURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve database url:", err)
		return 1
	}
	if err := migrations.Up(ctx, dbURL); err != nil {
		fmt.Fprintln(os.Stderr, "apply migrations:", err)
		return 1
	}
	pool, err := postgres.WaitForPool(ctx, dbURL, 30*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect database:", err)
		return 1
	}
	defer pool.Close()

	configs := []simulator.ProviderConfig{
		simulator.DefaultProviderConfig("alpha-pay", 0),
		simulator.DefaultProviderConfig("beta-pay", 0),
		simulator.DefaultProviderConfig("gamma-pay", 0),
	}
	service, err := simulator.NewService(simulator.NewPostgresStore(pool), configs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "build simulator service:", err)
		return 1
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(simulator.NewHTTPHandler(service, logger))
	defer server.Close()

	simulatorBaseURL = server.URL
	return m.Run()
}

type amountDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type operationResponse struct {
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference"`
	FailureClass      string    `json:"failure_class"`
	Amount            amountDTO `json:"amount"`
	OccurredAt        time.Time `json:"occurred_at"`
}

type errorResponse struct {
	Status     int    `json:"status"`
	Code       string `json:"code"`
	ErrorClass string `json:"error_class"`
}

type capabilitiesResponse struct {
	ProviderID     string   `json:"provider_id"`
	Currencies     []string `json:"currencies"`
	Operations     []string `json:"operations"`
	MinAmountMinor int64    `json:"min_amount_minor"`
	MaxAmountMinor int64    `json:"max_amount_minor"`
}

type statementLine struct {
	ProviderReference string    `json:"provider_reference"`
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	Amount            int64     `json:"amount"`
	Currency          string    `json:"currency"`
	OccurredAt        time.Time `json:"occurred_at"`
}

func sendJSON(method, url string, payload any) (int, []byte, error) {
	var reader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

func mustJSON(t *testing.T, method, url string, payload any) (int, []byte) {
	t.Helper()
	status, body, err := sendJSON(method, url, payload)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return status, body
}

func decodeOperation(t *testing.T, body []byte) operationResponse {
	t.Helper()
	var out operationResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode operation: %v; body=%s", err, body)
	}
	return out
}

func decodeError(t *testing.T, body []byte) errorResponse {
	t.Helper()
	var out errorResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode error: %v; body=%s", err, body)
	}
	return out
}

func authorizePayload(key, paymentID string, amount int64) map[string]any {
	return map[string]any{
		"idempotency_key": key,
		"payment_id":      paymentID,
		"reference":       "order-" + paymentID,
		"amount":          map[string]any{"minor_units": amount, "currency": "EUR"},
	}
}

func TestProviderContract(t *testing.T) {
	for _, provider := range []string{"alpha-pay", "beta-pay", "gamma-pay"} {
		provider := provider
		t.Run(provider, func(t *testing.T) {
			runProviderContract(t, provider)
		})
	}
}

func runProviderContract(t *testing.T, provider string) {
	t.Helper()
	base := simulatorBaseURL + "/_simulator/" + provider
	prefix := fmt.Sprintf("%s-%d", provider, time.Now().UnixNano())
	paymentID := "pay-" + prefix
	periodStart := time.Now().UTC().Add(-time.Minute)

	// Capabilities.
	status, body := mustJSON(t, http.MethodGet, base+"/capabilities", nil)
	if status != http.StatusOK {
		t.Fatalf("capabilities status = %d body=%s", status, body)
	}
	var caps capabilitiesResponse
	if err := json.Unmarshal(body, &caps); err != nil {
		t.Fatalf("decode capabilities: %v body=%s", err, body)
	}
	if caps.ProviderID != provider {
		t.Fatalf("capabilities provider_id = %q, want %q", caps.ProviderID, provider)
	}
	if caps.MinAmountMinor <= 0 || caps.MaxAmountMinor < caps.MinAmountMinor {
		t.Fatalf("capabilities amount range = [%d, %d]", caps.MinAmountMinor, caps.MaxAmountMinor)
	}
	for _, want := range []string{"AUTHORIZE", "CAPTURE", "CANCEL", "REFUND"} {
		if !contains(caps.Operations, want) {
			t.Fatalf("capabilities operations = %v, missing %s", caps.Operations, want)
		}
	}
	if !contains(caps.Currencies, "EUR") {
		t.Fatalf("capabilities currencies = %v, missing EUR", caps.Currencies)
	}

	// Successful operations.
	authKey := "auth-" + prefix
	status, body = mustJSON(t, http.MethodPost, base+"/operations/authorize", authorizePayload(authKey, paymentID, 100000))
	if status != http.StatusOK {
		t.Fatalf("authorize status = %d body=%s", status, body)
	}
	authOp := decodeOperation(t, body)
	if authOp.Operation != "AUTHORIZE" || authOp.Status != "SUCCEEDED" || authOp.ProviderReference == "" || authOp.Amount.MinorUnits != 100000 || authOp.Amount.Currency != "EUR" || authOp.OccurredAt.IsZero() {
		t.Fatalf("authorize response = %+v", authOp)
	}

	captureKey := "capture-" + prefix
	status, body = mustJSON(t, http.MethodPost, base+"/operations/capture", map[string]any{
		"idempotency_key": captureKey,
		"payment_id":      paymentID,
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if status != http.StatusOK {
		t.Fatalf("capture status = %d body=%s", status, body)
	}
	captureOp := decodeOperation(t, body)
	if captureOp.Operation != "CAPTURE" || captureOp.Status != "SUCCEEDED" || captureOp.ProviderReference == "" {
		t.Fatalf("capture response = %+v", captureOp)
	}

	cancelKey := "cancel-" + prefix
	status, body = mustJSON(t, http.MethodPost, base+"/operations/cancel", map[string]any{
		"idempotency_key": cancelKey,
		"payment_id":      paymentID,
	})
	if status != http.StatusOK {
		t.Fatalf("cancel status = %d body=%s", status, body)
	}
	cancelOp := decodeOperation(t, body)
	if cancelOp.Operation != "CANCEL" || cancelOp.Status != "SUCCEEDED" || cancelOp.ProviderReference == "" {
		t.Fatalf("cancel response = %+v", cancelOp)
	}

	refundKey := "refund-" + prefix
	status, body = mustJSON(t, http.MethodPost, base+"/operations/refund", map[string]any{
		"idempotency_key": refundKey,
		"payment_id":      paymentID,
		"refund_id":       "refund-id-" + prefix,
		"amount":          map[string]any{"minor_units": 50000, "currency": "EUR"},
	})
	if status != http.StatusOK {
		t.Fatalf("refund status = %d body=%s", status, body)
	}
	refundOp := decodeOperation(t, body)
	if refundOp.Operation != "REFUND" || refundOp.Status != "SUCCEEDED" || refundOp.ProviderReference == "" || refundOp.Amount.MinorUnits != 50000 {
		t.Fatalf("refund response = %+v", refundOp)
	}

	// Idempotent replay.
	status, body = mustJSON(t, http.MethodPost, base+"/operations/authorize", authorizePayload(authKey, paymentID, 100000))
	if status != http.StatusOK {
		t.Fatalf("replay status = %d body=%s", status, body)
	}
	replay := decodeOperation(t, body)
	if replay.ProviderReference != authOp.ProviderReference || replay.Status != authOp.Status || !replay.OccurredAt.Equal(authOp.OccurredAt) {
		t.Fatalf("replay = %+v, want %+v", replay, authOp)
	}

	// Same key with a different payload or operation is a conflict.
	status, body = mustJSON(t, http.MethodPost, base+"/operations/authorize", authorizePayload(authKey, paymentID, 200000))
	if status != http.StatusConflict {
		t.Fatalf("different payload status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "IDEMPOTENCY_CONFLICT" || problem.ErrorClass != "DEFINITIVE_FAILURE" {
		t.Fatalf("conflict problem = %+v", problem)
	}
	status, body = mustJSON(t, http.MethodPost, base+"/operations/capture", map[string]any{
		"idempotency_key": authKey,
		"payment_id":      paymentID,
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if status != http.StatusConflict {
		t.Fatalf("same key different operation status = %d body=%s", status, body)
	}

	// Status query for an existing and an unknown key.
	status, body = mustJSON(t, http.MethodGet, base+"/operations/"+authKey, nil)
	if status != http.StatusOK {
		t.Fatalf("status existing = %d body=%s", status, body)
	}
	if got := decodeOperation(t, body); got.ProviderReference != authOp.ProviderReference || got.Status != authOp.Status {
		t.Fatalf("status existing = %+v, want %+v", got, authOp)
	}
	status, body = mustJSON(t, http.MethodGet, base+"/operations/unknown-"+prefix, nil)
	if status != http.StatusNotFound {
		t.Fatalf("status unknown = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "OPERATION_NOT_FOUND" || problem.ErrorClass != "NO_EFFECT" {
		t.Fatalf("unknown problem = %+v", problem)
	}

	// Statement by period.
	periodEnd := time.Now().UTC().Add(time.Minute)
	statementURL := base + "/statements?from=" + periodStart.Format(time.RFC3339) + "&to=" + periodEnd.Format(time.RFC3339)
	status, body = mustJSON(t, http.MethodGet, statementURL, nil)
	if status != http.StatusOK {
		t.Fatalf("statement status = %d body=%s", status, body)
	}
	var lines []statementLine
	if err := json.Unmarshal(body, &lines); err != nil {
		t.Fatalf("decode statement: %v body=%s", err, body)
	}
	wantKeys := []string{authKey, captureKey, cancelKey, refundKey}
	for _, key := range wantKeys {
		count := 0
		for _, line := range lines {
			if line.IdempotencyKey == key {
				count++
				if line.Status != "SUCCEEDED" || line.OccurredAt.IsZero() || line.Currency == "" {
					t.Fatalf("statement line = %+v", line)
				}
				switch key {
				case authKey:
					if line.Operation != "AUTHORIZE" || line.Amount != 100000 || line.Currency != "EUR" || line.ProviderReference != authOp.ProviderReference {
						t.Fatalf("authorize statement line = %+v", line)
					}
				case refundKey:
					if line.Operation != "REFUND" || line.Amount != 50000 || line.Currency != "EUR" {
						t.Fatalf("refund statement line = %+v", line)
					}
				}
			}
		}
		if count != 1 {
			t.Fatalf("statement lines for %s = %d, want 1", key, count)
		}
	}
	emptyURL := base + "/statements?from=" + periodEnd.Add(time.Hour).Format(time.RFC3339) + "&to=" + periodEnd.Add(2*time.Hour).Format(time.RFC3339)
	status, body = mustJSON(t, http.MethodGet, emptyURL, nil)
	if status != http.StatusOK {
		t.Fatalf("empty statement status = %d body=%s", status, body)
	}
	var emptyLines []statementLine
	if err := json.Unmarshal(body, &emptyLines); err != nil {
		t.Fatalf("decode empty statement: %v body=%s", err, body)
	}
	if len(emptyLines) != 0 {
		t.Fatalf("empty statement lines = %d, want 0", len(emptyLines))
	}

	// Configurable faults have the same observable behavior on every provider.
	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": "AUTHORIZE", "mode": "DECLINE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set decline fault = %d body=%s", status, body)
	}
	declineKey := "decline-" + prefix
	status, body = mustJSON(t, http.MethodPost, base+"/operations/authorize", authorizePayload(declineKey, paymentID, 100000))
	if status != http.StatusOK {
		t.Fatalf("decline authorize status = %d body=%s", status, body)
	}
	if declined := decodeOperation(t, body); declined.Status != "FAILED" || declined.FailureClass != "DECLINED" {
		t.Fatalf("decline response = %+v", declined)
	}
	status, body = mustJSON(t, http.MethodGet, base+"/operations/"+declineKey, nil)
	if status != http.StatusOK || decodeOperation(t, body).Status != "FAILED" {
		t.Fatalf("decline status query = %d %s", status, body)
	}

	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": "CAPTURE", "mode": "UNAVAILABLE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set unavailable fault = %d body=%s", status, body)
	}
	unavailableKey := "unavailable-" + prefix
	status, body = mustJSON(t, http.MethodPost, base+"/operations/capture", map[string]any{
		"idempotency_key": unavailableKey,
		"payment_id":      paymentID,
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if status != http.StatusServiceUnavailable {
		t.Fatalf("unavailable capture status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "PROVIDER_UNAVAILABLE" || problem.ErrorClass != "NO_EFFECT" {
		t.Fatalf("unavailable problem = %+v", problem)
	}
	status, _ = mustJSON(t, http.MethodGet, base+"/operations/"+unavailableKey, nil)
	if status != http.StatusNotFound {
		t.Fatalf("unavailable status query = %d, want 404", status)
	}

	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": "CANCEL", "mode": "DROP_RESPONSE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set drop fault = %d body=%s", status, body)
	}
	dropKey := "drop-" + prefix
	dropPayload := map[string]any{"idempotency_key": dropKey, "payment_id": paymentID}
	if _, _, err := sendJSON(http.MethodPost, base+"/operations/cancel", dropPayload); err == nil {
		t.Fatal("drop-response cancel returned a response, want transport error")
	}
	status, body = mustJSON(t, http.MethodGet, base+"/operations/"+dropKey, nil)
	if status != http.StatusOK {
		t.Fatalf("dropped operation status = %d body=%s", status, body)
	}
	if dropped := decodeOperation(t, body); dropped.Status != "SUCCEEDED" || dropped.ProviderReference == "" {
		t.Fatalf("dropped operation = %+v", dropped)
	}

	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": "REFUND", "mode": "LATENCY", "remaining": 1, "latency_ms": 50,
	})
	if status != http.StatusOK {
		t.Fatalf("set latency fault = %d body=%s", status, body)
	}
	start := time.Now()
	status, body = mustJSON(t, http.MethodPost, base+"/operations/refund", map[string]any{
		"idempotency_key": "latency-" + prefix,
		"payment_id":      paymentID,
		"refund_id":       "latency-refund-" + prefix,
		"amount":          map[string]any{"minor_units": 1000, "currency": "EUR"},
	})
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("latency refund elapsed = %s, want >= 50ms", elapsed)
	}
	if status != http.StatusOK {
		t.Fatalf("latency refund status = %d body=%s", status, body)
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}
