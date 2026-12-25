package providers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

func newTestGateway(t *testing.T, baseURL string, timeoutMS int) *providers.HTTPGateway {
	t.Helper()
	gateway, err := providers.NewHTTPGateway(providers.ProviderConfig{
		ID:        "alpha-pay",
		BaseURL:   baseURL,
		TimeoutMS: timeoutMS,
	})
	if err != nil {
		t.Fatalf("NewHTTPGateway() unexpected error = %v", err)
	}
	return gateway
}

func authorizeRequest(key string) providers.AuthorizeRequest {
	return providers.AuthorizeRequest{
		ProviderID:     "alpha-pay",
		IdempotencyKey: key,
		PaymentID:      "pay_1",
		Reference:      "order-1",
		Amount:         providers.Amount{MinorUnits: 100000, Currency: "EUR"},
	}
}

func TestHTTPGatewayConnectionRefusedIsNoEffect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	gateway := newTestGateway(t, url, 500)
	_, err := gateway.Authorize(context.Background(), authorizeRequest("key-1"))
	var providerErr *providers.Error
	if !errors.As(err, &providerErr) {
		t.Fatalf("Authorize() error = %v, want *providers.Error", err)
	}
	if providerErr.Class != providers.ErrorClassNoEffect {
		t.Fatalf("error class = %s, want %s (%v)", providerErr.Class, providers.ErrorClassNoEffect, providerErr)
	}
}

func TestHTTPGatewayTimeoutAfterSendIsUnknownOutcome(t *testing.T) {
	var received atomic.Bool
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(true)
		select {
		case <-release:
		case <-time.After(500 * time.Millisecond):
		}
		_, _ = w.Write([]byte(`{"status":"SUCCEEDED","provider_reference":"ref_late"}`))
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})

	gateway := newTestGateway(t, server.URL, 50)
	_, err := gateway.Authorize(context.Background(), authorizeRequest("key-timeout"))
	if !received.Load() {
		t.Fatal("provider did not receive the request before timing out")
	}
	var providerErr *providers.Error
	if !errors.As(err, &providerErr) {
		t.Fatalf("Authorize() error = %v, want *providers.Error", err)
	}
	if providerErr.Class != providers.ErrorClassUnknownOutcome || providerErr.Code != "TIMEOUT" {
		t.Fatalf("error = %+v, want UNKNOWN_OUTCOME/TIMEOUT", providerErr)
	}
}

func TestHTTPGatewayExplicitRejectionIsDefinitiveFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"status":409,"code":"IDEMPOTENCY_CONFLICT","detail":"idempotency key reused","error_class":"DEFINITIVE_FAILURE"}`))
	}))
	t.Cleanup(server.Close)

	gateway := newTestGateway(t, server.URL, 500)
	_, err := gateway.Authorize(context.Background(), authorizeRequest("key-conflict"))
	var providerErr *providers.Error
	if !errors.As(err, &providerErr) {
		t.Fatalf("Authorize() error = %v, want *providers.Error", err)
	}
	if providerErr.Class != providers.ErrorClassDefinitiveFailure || providerErr.Code != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("error = %+v, want DEFINITIVE_FAILURE/IDEMPOTENCY_CONFLICT", providerErr)
	}
}

func TestHTTPGatewayDifferentKeySamePayloadIsNotConflict(t *testing.T) {
	var (
		mu      sync.Mutex
		refs    = map[string]string{}
		counter int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			IdempotencyKey string `json:"idempotency_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		ref, ok := refs[req.IdempotencyKey]
		if !ok {
			counter++
			ref = fmt.Sprintf("ref_%d", counter)
			refs[req.IdempotencyKey] = ref
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"idempotency_key":    req.IdempotencyKey,
			"operation":          providers.OperationAuthorize,
			"status":             providers.StatusSucceeded,
			"provider_reference": ref,
			"failure_class":      "",
			"amount":             map[string]any{"minor_units": 100000, "currency": "EUR"},
			"occurred_at":        time.Now().UTC(),
		})
	}))
	t.Cleanup(server.Close)

	gateway := newTestGateway(t, server.URL, 500)
	first, err := gateway.Authorize(context.Background(), authorizeRequest("key-1"))
	if err != nil {
		t.Fatalf("first Authorize() unexpected error = %v", err)
	}
	second, err := gateway.Authorize(context.Background(), authorizeRequest("key-2"))
	if err != nil {
		t.Fatalf("second Authorize() unexpected error = %v", err)
	}
	if first.ProviderReference == second.ProviderReference {
		t.Fatalf("different keys returned the same reference %q", first.ProviderReference)
	}
	replay, err := gateway.Authorize(context.Background(), authorizeRequest("key-1"))
	if err != nil {
		t.Fatalf("replay Authorize() unexpected error = %v", err)
	}
	if replay.ProviderReference != first.ProviderReference {
		t.Fatalf("replay reference = %q, want %q", replay.ProviderReference, first.ProviderReference)
	}
}

func TestHTTPGatewayMapsStatusCapabilitiesAndStatement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/_simulator/alpha-pay/operations/known":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"idempotency_key":    "known",
				"operation":          providers.OperationAuthorize,
				"status":             providers.StatusSucceeded,
				"provider_reference": "ref_known",
				"failure_class":      "",
				"amount":             map[string]any{"minor_units": 100000, "currency": "EUR"},
				"occurred_at":        time.Now().UTC(),
			})
		case "/_simulator/alpha-pay/operations/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":404,"code":"OPERATION_NOT_FOUND","detail":"operation not found","error_class":"NO_EFFECT"}`))
		case "/_simulator/alpha-pay/capabilities":
			_ = json.NewEncoder(w).Encode(providers.Capabilities{
				ProviderID:     "alpha-pay",
				Currencies:     []string{"EUR"},
				Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel},
				MinAmountMinor: 1,
				MaxAmountMinor: 1000,
			})
		case "/_simulator/alpha-pay/statements":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"provider_reference": "ref_known",
				"idempotency_key":    "known",
				"operation":          providers.OperationAuthorize,
				"status":             providers.StatusSucceeded,
				"amount":             100000,
				"currency":           "EUR",
				"occurred_at":        time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	gateway := newTestGateway(t, server.URL, 500)
	status, err := gateway.GetStatus(context.Background(), providers.StatusRequest{ProviderID: "alpha-pay", IdempotencyKey: "known"})
	if err != nil || status.Status != providers.StatusSucceeded || status.ProviderReference != "ref_known" {
		t.Fatalf("GetStatus(known) = %+v, %v", status, err)
	}
	missing, err := gateway.GetStatus(context.Background(), providers.StatusRequest{ProviderID: "alpha-pay", IdempotencyKey: "missing"})
	if err != nil || missing.Status != providers.StatusNotFound {
		t.Fatalf("GetStatus(missing) = %+v, %v", missing, err)
	}
	caps, err := gateway.Capabilities(context.Background())
	if err != nil || caps.ProviderID != "alpha-pay" || len(caps.Operations) != 3 {
		t.Fatalf("Capabilities() = %+v, %v", caps, err)
	}
	from := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)
	lines, err := gateway.Statement(context.Background(), "alpha-pay", from, to)
	if err != nil || len(lines) != 1 || lines[0].ProviderReference != "ref_known" || lines[0].AmountMinor != 100000 || lines[0].Currency != "EUR" {
		t.Fatalf("Statement() = %+v, %v", lines, err)
	}
	if _, err := gateway.Statement(context.Background(), "beta-pay", from, to); err == nil {
		t.Fatal("Statement() with mismatched provider error = nil, want error")
	}
}
