package performance

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

type fakeLoadEnvironment struct {
	payments   []map[string]any
	timelines  map[string]map[string]any
	statements map[string][]map[string]any
	httpServer *httptest.Server
}

func newFakeLoadEnvironment(t *testing.T, env *fakeLoadEnvironment) *harness.InvariantReport {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/payments", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"data": env.payments, "next_cursor": ""})
	})
	mux.HandleFunc("/v1/payments/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/v1/payments/")
		paymentID := strings.TrimSuffix(path, "/timeline")
		timeline, ok := env.timelines[paymentID]
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, timeline)
	})
	mux.HandleFunc("/_simulator/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) < 3 || parts[2] != "statements" {
			http.NotFound(w, r)
			return
		}
		lines := env.statements[parts[1]]
		if lines == nil {
			lines = []map[string]any{}
		}
		writeJSON(w, lines)
	})
	env.httpServer = httptest.NewServer(mux)
	t.Cleanup(env.httpServer.Close)
	providers := make(map[string]string)
	for providerID := range env.statements {
		providers[providerID] = env.httpServer.URL
	}
	if len(providers) == 0 {
		providers["alpha-pay"] = env.httpServer.URL
	}
	report := harness.VerifyFinancialInvariants(context.Background(), harness.InvariantOptions{
		APIURL:    env.httpServer.URL,
		Token:     "test-token",
		Providers: providers,
		From:      time.Now().UTC().Add(-time.Hour),
		To:        time.Now().UTC().Add(time.Hour),
	})
	return &report
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func capturedPaymentJSON(id string) map[string]any {
	return map[string]any{
		"id":              id,
		"merchant_id":     "mer_bench",
		"amount":          map[string]any{"minor_units": 10000, "currency": "EUR"},
		"status":          "CAPTURED",
		"captured_amount": map[string]any{"minor_units": 10000, "currency": "EUR"},
		"refunded_amount": map[string]any{"minor_units": 0, "currency": "EUR"},
		"reference":       "order-" + id,
	}
}

func consistentTimelineJSON() map[string]any {
	return map[string]any{
		"attempts": []map[string]any{
			{"id": "att_auth", "payment_id": "pay_1", "provider_id": "alpha-pay", "operation": "AUTHORIZE", "status": "SUCCEEDED", "provider_reference": "ref_auth"},
			{"id": "att_cap", "payment_id": "pay_1", "provider_id": "alpha-pay", "operation": "CAPTURE", "status": "SUCCEEDED", "provider_reference": "ref_cap"},
		},
		"provider_operations": []map[string]any{
			{"id": "pop_auth", "payment_id": "pay_1", "provider_id": "alpha-pay", "type": "AUTHORIZE", "state": "SUCCEEDED", "provider_reference": "ref_auth"},
			{"id": "pop_cap", "payment_id": "pay_1", "provider_id": "alpha-pay", "type": "CAPTURE", "state": "SUCCEEDED", "provider_reference": "ref_cap"},
		},
		"ledger_entries": []map[string]any{
			{
				"id":          "lje_1",
				"payment_id":  "pay_1",
				"source_type": "capture",
				"postings": []map[string]any{
					{"account_id": "lac_provider", "direction": "DEBIT", "amount": map[string]any{"minor_units": 10000, "currency": "EUR"}},
					{"account_id": "lac_merchant", "direction": "CREDIT", "amount": map[string]any{"minor_units": 10000, "currency": "EUR"}},
				},
			},
		},
	}
}

func consistentStatementsJSON() map[string][]map[string]any {
	return map[string][]map[string]any{
		"alpha-pay": {
			{"provider_reference": "ref_auth", "idempotency_key": "key_auth", "operation": "AUTHORIZE", "status": "SUCCEEDED", "amount": 10000, "currency": "EUR"},
			{"provider_reference": "ref_cap", "idempotency_key": "key_cap", "operation": "CAPTURE", "status": "SUCCEEDED", "amount": 10000, "currency": "EUR"},
		},
	}
}

func TestVerifyFinancialInvariantsRetriesRateLimitedRequests(t *testing.T) {
	env := &fakeLoadEnvironment{
		payments:   []map[string]any{capturedPaymentJSON("pay_1")},
		timelines:  map[string]map[string]any{"pay_1": consistentTimelineJSON()},
		statements: consistentStatementsJSON(),
	}
	mux := http.NewServeMux()
	rateLimited := false
	mux.HandleFunc("/v1/payments", func(w http.ResponseWriter, r *http.Request) {
		if !rateLimited {
			rateLimited = true
			w.Header().Set("Retry-After", "0")
			http.Error(w, `{"code":"RATE_LIMITED"}`, http.StatusTooManyRequests)
			return
		}
		writeJSON(w, map[string]any{"data": env.payments, "next_cursor": ""})
	})
	mux.HandleFunc("/v1/payments/", func(w http.ResponseWriter, r *http.Request) {
		paymentID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/payments/"), "/timeline")
		writeJSON(w, env.timelines[paymentID])
	})
	mux.HandleFunc("/_simulator/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		writeJSON(w, env.statements[parts[1]])
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	report := harness.VerifyFinancialInvariants(context.Background(), harness.InvariantOptions{
		APIURL:    server.URL,
		Token:     "test-token",
		Providers: map[string]string{"alpha-pay": server.URL},
		From:      time.Now().UTC().Add(-time.Hour),
		To:        time.Now().UTC().Add(time.Hour),
	})
	if !report.OK() {
		t.Fatalf("report violations = %v, want none after retrying 429", report.Violations)
	}
	if !rateLimited {
		t.Fatal("fake server did not return 429; retry path was not exercised")
	}
}

func TestVerifyFinancialInvariantsPassesOnConsistentData(t *testing.T) {
	env := &fakeLoadEnvironment{
		payments:   []map[string]any{capturedPaymentJSON("pay_1")},
		timelines:  map[string]map[string]any{"pay_1": consistentTimelineJSON()},
		statements: consistentStatementsJSON(),
	}
	report := newFakeLoadEnvironment(t, env)
	if !report.OK() {
		t.Fatalf("report violations = %v, want none", report.Violations)
	}
	if report.PaymentsChecked != 1 || report.LedgerEntriesChecked != 1 || report.ExternalOperationsChecked != 2 {
		t.Fatalf("report = %+v", report)
	}
}

func TestVerifyFinancialInvariantsDetectsDuplicateCharge(t *testing.T) {
	timeline := consistentTimelineJSON()
	timeline["provider_operations"] = append(timeline["provider_operations"].([]map[string]any), map[string]any{
		"id": "pop_auth_2", "payment_id": "pay_1", "provider_id": "alpha-pay", "type": "AUTHORIZE", "state": "SUCCEEDED", "provider_reference": "ref_auth_2",
	})
	statements := consistentStatementsJSON()
	statements["alpha-pay"] = append(statements["alpha-pay"], map[string]any{
		"provider_reference": "ref_auth_2", "idempotency_key": "key_auth_2", "operation": "AUTHORIZE", "status": "SUCCEEDED", "amount": 10000, "currency": "EUR",
	})
	env := &fakeLoadEnvironment{
		payments:   []map[string]any{capturedPaymentJSON("pay_1")},
		timelines:  map[string]map[string]any{"pay_1": timeline},
		statements: statements,
	}
	report := newFakeLoadEnvironment(t, env)
	if report.OK() {
		t.Fatal("report OK with duplicate charges, want violations")
	}
	if !containsViolation(report.Violations, "successful external authorizations") {
		t.Fatalf("violations = %v, want duplicate authorization violation", report.Violations)
	}
}

func TestVerifyFinancialInvariantsDetectsUnbalancedLedgerEntry(t *testing.T) {
	timeline := consistentTimelineJSON()
	timeline["ledger_entries"] = []map[string]any{
		{
			"id": "lje_bad", "payment_id": "pay_1", "source_type": "capture",
			"postings": []map[string]any{
				{"account_id": "lac_provider", "direction": "DEBIT", "amount": map[string]any{"minor_units": 10000, "currency": "EUR"}},
				{"account_id": "lac_merchant", "direction": "CREDIT", "amount": map[string]any{"minor_units": 9000, "currency": "EUR"}},
			},
		},
	}
	env := &fakeLoadEnvironment{
		payments:   []map[string]any{capturedPaymentJSON("pay_1")},
		timelines:  map[string]map[string]any{"pay_1": timeline},
		statements: consistentStatementsJSON(),
	}
	report := newFakeLoadEnvironment(t, env)
	if report.OK() || !containsViolation(report.Violations, "unbalanced") {
		t.Fatalf("violations = %v, want unbalanced violation", report.Violations)
	}
}

func TestVerifyFinancialInvariantsDetectsConfirmedPaymentWithoutLedgerEntry(t *testing.T) {
	timeline := consistentTimelineJSON()
	timeline["ledger_entries"] = []map[string]any{}
	env := &fakeLoadEnvironment{
		payments:   []map[string]any{capturedPaymentJSON("pay_1")},
		timelines:  map[string]map[string]any{"pay_1": timeline},
		statements: consistentStatementsJSON(),
	}
	report := newFakeLoadEnvironment(t, env)
	if report.OK() || !containsViolation(report.Violations, "without a capture ledger entry") {
		t.Fatalf("violations = %v, want confirmed payment without entry violation", report.Violations)
	}
}

func containsViolation(violations []string, substring string) bool {
	for _, violation := range violations {
		if strings.Contains(violation, substring) {
			return true
		}
	}
	return false
}

func TestVerifyLoadInvariantsAgainstRunningStack(t *testing.T) {
	apiURL := strings.TrimSpace(os.Getenv("NEXO_BENCH_API_URL"))
	if apiURL == "" {
		t.Skip("NEXO_BENCH_API_URL is not set; skipping live load invariant verification")
	}
	token := strings.TrimSpace(os.Getenv("NEXO_BENCH_TOKEN"))
	client := &http.Client{Timeout: 15 * time.Second}
	if token == "" {
		body, _ := json.Marshal(map[string]any{
			"tenant_id":   "ten_dev",
			"merchant_id": "mer_dev",
			"subject":     "bench-verifier",
			"roles":       []string{"admin"},
		})
		resp, err := client.Post(apiURL+"/_dev/tokens", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("mint bench token: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var payload struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.Token == "" {
			t.Fatalf("decode bench token: %v", err)
		}
		token = payload.Token
	}
	providers := make(map[string]string)
	for _, pair := range strings.Split(os.Getenv("NEXO_BENCH_PROVIDERS"), ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 {
			t.Fatalf("invalid NEXO_BENCH_PROVIDERS entry %q", pair)
		}
		providers[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	if len(providers) == 0 {
		t.Fatal("NEXO_BENCH_PROVIDERS is required with NEXO_BENCH_API_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	report := harness.VerifyFinancialInvariants(ctx, harness.InvariantOptions{
		APIURL:     apiURL,
		Token:      token,
		Providers:  providers,
		HTTPClient: client,
		From:       time.Now().UTC().Add(-24 * time.Hour),
		To:         time.Now().UTC().Add(time.Hour),
	})
	if !report.OK() {
		t.Fatalf("load invariants violated: %v", report.Violations)
	}
	t.Logf("load invariants: payments=%d ledger_entries=%d external_operations=%d",
		report.PaymentsChecked, report.LedgerEntriesChecked, report.ExternalOperationsChecked)
}
