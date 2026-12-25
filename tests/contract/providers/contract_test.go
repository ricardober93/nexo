package providers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/ricardober93/nexo/internal/providers"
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

func contractProviderConfig(provider string) providers.ProviderConfig {
	return providers.ProviderConfig{
		ID:        provider,
		BaseURL:   simulatorBaseURL,
		TimeoutMS: 5000,
		Capabilities: providers.Capabilities{
			ProviderID:     provider,
			Currencies:     []string{"EUR", "USD"},
			Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
			MinAmountMinor: 1,
			MaxAmountMinor: 1_000_000_000_000,
		},
	}
}

func requireProviderError(t *testing.T, err error, class providers.ErrorClass, code string) {
	t.Helper()
	var providerErr *providers.Error
	if !errors.As(err, &providerErr) {
		t.Fatalf("error = %v, want *providers.Error", err)
	}
	if providerErr.Class != class {
		t.Fatalf("error class = %s, want %s (%v)", providerErr.Class, class, providerErr)
	}
	if code != "" && providerErr.Code != code {
		t.Fatalf("error code = %q, want %q (%v)", providerErr.Code, code, providerErr)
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
	ctx := context.Background()
	registry, err := providers.NewRegistry([]providers.ProviderConfig{contractProviderConfig(provider)})
	if err != nil {
		t.Fatalf("NewRegistry() unexpected error = %v", err)
	}
	gateway, err := registry.Gateway(provider)
	if err != nil {
		t.Fatalf("Gateway() unexpected error = %v", err)
	}
	var statementClient providers.StatementClient = registry

	base := simulatorBaseURL + "/_simulator/" + provider
	prefix := fmt.Sprintf("%s-%d", provider, time.Now().UnixNano())
	paymentID := "pay-" + prefix
	amount := providers.Amount{MinorUnits: 100000, Currency: "EUR"}
	periodStart := time.Now().UTC().Add(-time.Minute)

	// Capabilities through the HTTP port.
	caps, err := gateway.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities() unexpected error = %v", err)
	}
	if caps.ProviderID != provider {
		t.Fatalf("capabilities provider_id = %q, want %q", caps.ProviderID, provider)
	}
	if caps.MinAmountMinor <= 0 || caps.MaxAmountMinor < caps.MinAmountMinor {
		t.Fatalf("capabilities amount range = [%d, %d]", caps.MinAmountMinor, caps.MaxAmountMinor)
	}
	for _, want := range []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund} {
		if !contains(caps.Operations, want) {
			t.Fatalf("capabilities operations = %v, missing %s", caps.Operations, want)
		}
	}
	if !contains(caps.Currencies, "EUR") {
		t.Fatalf("capabilities currencies = %v, missing EUR", caps.Currencies)
	}

	// Successful operations through the port.
	authKey := "auth-" + prefix
	authOp, err := gateway.Authorize(ctx, providers.AuthorizeRequest{
		ProviderID:     provider,
		IdempotencyKey: authKey,
		PaymentID:      paymentID,
		Reference:      "order-" + paymentID,
		Amount:         amount,
	})
	if err != nil {
		t.Fatalf("Authorize() unexpected error = %v", err)
	}
	if authOp.Status != providers.StatusSucceeded || authOp.ProviderReference == "" {
		t.Fatalf("authorize response = %+v", authOp)
	}

	captureKey := "capture-" + prefix
	captureOp, err := gateway.Capture(ctx, providers.CaptureRequest{
		ProviderID:     provider,
		IdempotencyKey: captureKey,
		PaymentID:      paymentID,
		Amount:         amount,
	})
	if err != nil {
		t.Fatalf("Capture() unexpected error = %v", err)
	}
	if captureOp.Status != providers.StatusSucceeded || captureOp.ProviderReference == "" {
		t.Fatalf("capture response = %+v", captureOp)
	}

	cancelKey := "cancel-" + prefix
	cancelOp, err := gateway.Cancel(ctx, providers.CancelRequest{
		ProviderID:     provider,
		IdempotencyKey: cancelKey,
		PaymentID:      paymentID,
	})
	if err != nil {
		t.Fatalf("Cancel() unexpected error = %v", err)
	}
	if cancelOp.Status != providers.StatusSucceeded || cancelOp.ProviderReference == "" {
		t.Fatalf("cancel response = %+v", cancelOp)
	}

	refundKey := "refund-" + prefix
	refundOp, err := gateway.Refund(ctx, providers.RefundRequest{
		ProviderID:     provider,
		IdempotencyKey: refundKey,
		PaymentID:      paymentID,
		RefundID:       "refund-id-" + prefix,
		Amount:         providers.Amount{MinorUnits: 50000, Currency: "EUR"},
	})
	if err != nil {
		t.Fatalf("Refund() unexpected error = %v", err)
	}
	if refundOp.Status != providers.StatusSucceeded || refundOp.ProviderReference == "" {
		t.Fatalf("refund response = %+v", refundOp)
	}

	// Idempotent replay.
	replay, err := gateway.Authorize(ctx, providers.AuthorizeRequest{
		ProviderID:     provider,
		IdempotencyKey: authKey,
		PaymentID:      paymentID,
		Reference:      "order-" + paymentID,
		Amount:         amount,
	})
	if err != nil {
		t.Fatalf("replay Authorize() unexpected error = %v", err)
	}
	if replay.ProviderReference != authOp.ProviderReference || replay.Status != authOp.Status {
		t.Fatalf("replay = %+v, want %+v", replay, authOp)
	}

	// Same key with a different payload or operation is a conflict.
	_, err = gateway.Authorize(ctx, providers.AuthorizeRequest{
		ProviderID:     provider,
		IdempotencyKey: authKey,
		PaymentID:      paymentID,
		Reference:      "order-" + paymentID,
		Amount:         providers.Amount{MinorUnits: 200000, Currency: "EUR"},
	})
	requireProviderError(t, err, providers.ErrorClassDefinitiveFailure, "IDEMPOTENCY_CONFLICT")
	_, err = gateway.Capture(ctx, providers.CaptureRequest{
		ProviderID:     provider,
		IdempotencyKey: authKey,
		PaymentID:      paymentID,
		Amount:         amount,
	})
	requireProviderError(t, err, providers.ErrorClassDefinitiveFailure, "IDEMPOTENCY_CONFLICT")

	// Status query for an existing and an unknown key.
	existing, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: provider, IdempotencyKey: authKey})
	if err != nil {
		t.Fatalf("GetStatus(existing) unexpected error = %v", err)
	}
	if existing.Status != authOp.Status || existing.ProviderReference != authOp.ProviderReference {
		t.Fatalf("GetStatus(existing) = %+v, want %+v", existing, authOp)
	}
	unknown, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: provider, IdempotencyKey: "unknown-" + prefix})
	if err != nil || unknown.Status != providers.StatusNotFound {
		t.Fatalf("GetStatus(unknown) = %+v, %v, want NOT_FOUND", unknown, err)
	}

	// Statement by period through StatementClient.
	periodEnd := time.Now().UTC().Add(time.Minute)
	lines, err := statementClient.Statement(ctx, provider, periodStart, periodEnd)
	if err != nil {
		t.Fatalf("Statement() unexpected error = %v", err)
	}
	for _, key := range []string{authKey, captureKey, cancelKey, refundKey} {
		count := 0
		for _, line := range lines {
			if line.IdempotencyKey == key {
				count++
				if line.Status != providers.StatusSucceeded || line.OccurredAt.IsZero() || line.Currency == "" || line.ProviderReference == "" {
					t.Fatalf("statement line = %+v", line)
				}
				switch key {
				case authKey:
					if line.Operation != providers.OperationAuthorize || line.AmountMinor != 100000 || line.Currency != "EUR" || line.ProviderReference != authOp.ProviderReference {
						t.Fatalf("authorize statement line = %+v", line)
					}
				case refundKey:
					if line.Operation != providers.OperationRefund || line.AmountMinor != 50000 || line.Currency != "EUR" {
						t.Fatalf("refund statement line = %+v", line)
					}
				}
			}
		}
		if count != 1 {
			t.Fatalf("statement lines for %s = %d, want 1", key, count)
		}
	}
	emptyLines, err := statementClient.Statement(ctx, provider, periodEnd.Add(time.Hour), periodEnd.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Statement(empty) unexpected error = %v", err)
	}
	if len(emptyLines) != 0 {
		t.Fatalf("empty statement lines = %d, want 0", len(emptyLines))
	}

	// Configurable faults keep the same observable behavior on every provider.
	status, body := mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": providers.OperationAuthorize, "mode": "DECLINE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set decline fault = %d body=%s", status, body)
	}
	declineKey := "decline-" + prefix
	declined, err := gateway.Authorize(ctx, providers.AuthorizeRequest{
		ProviderID:     provider,
		IdempotencyKey: declineKey,
		PaymentID:      paymentID,
		Reference:      "order-" + paymentID,
		Amount:         amount,
	})
	if err != nil {
		t.Fatalf("decline Authorize() unexpected error = %v", err)
	}
	if declined.Status != providers.StatusFailed || declined.FailureClass != providers.FailureDeclined {
		t.Fatalf("decline response = %+v", declined)
	}
	declinedStatus, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: provider, IdempotencyKey: declineKey})
	if err != nil || declinedStatus.Status != providers.StatusFailed {
		t.Fatalf("decline status = %+v, %v", declinedStatus, err)
	}

	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": providers.OperationCapture, "mode": "UNAVAILABLE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set unavailable fault = %d body=%s", status, body)
	}
	unavailableKey := "unavailable-" + prefix
	_, err = gateway.Capture(ctx, providers.CaptureRequest{
		ProviderID:     provider,
		IdempotencyKey: unavailableKey,
		PaymentID:      paymentID,
		Amount:         amount,
	})
	requireProviderError(t, err, providers.ErrorClassNoEffect, "PROVIDER_UNAVAILABLE")
	unavailableStatus, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: provider, IdempotencyKey: unavailableKey})
	if err != nil || unavailableStatus.Status != providers.StatusNotFound {
		t.Fatalf("unavailable status = %+v, %v, want NOT_FOUND", unavailableStatus, err)
	}

	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": providers.OperationCancel, "mode": "DROP_RESPONSE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set drop fault = %d body=%s", status, body)
	}
	dropKey := "drop-" + prefix
	_, err = gateway.Cancel(ctx, providers.CancelRequest{
		ProviderID:     provider,
		IdempotencyKey: dropKey,
		PaymentID:      paymentID,
	})
	requireProviderError(t, err, providers.ErrorClassUnknownOutcome, "")
	dropped, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: provider, IdempotencyKey: dropKey})
	if err != nil || dropped.Status != providers.StatusSucceeded || dropped.ProviderReference == "" {
		t.Fatalf("dropped status = %+v, %v", dropped, err)
	}

	status, body = mustJSON(t, http.MethodPost, base+"/faults", map[string]any{
		"operation": providers.OperationRefund, "mode": "LATENCY", "remaining": 1, "latency_ms": 50,
	})
	if status != http.StatusOK {
		t.Fatalf("set latency fault = %d body=%s", status, body)
	}
	start := time.Now()
	latencyOp, err := gateway.Refund(ctx, providers.RefundRequest{
		ProviderID:     provider,
		IdempotencyKey: "latency-" + prefix,
		PaymentID:      paymentID,
		RefundID:       "latency-refund-" + prefix,
		Amount:         providers.Amount{MinorUnits: 1000, Currency: "EUR"},
	})
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("latency refund elapsed = %s, want >= 50ms", elapsed)
	}
	if err != nil || latencyOp.Status != providers.StatusSucceeded {
		t.Fatalf("latency refund = %+v, %v", latencyOp, err)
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
