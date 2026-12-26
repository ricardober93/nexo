package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMetricsExposeREDAndFinancialSeries(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	createResp := api.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 2500, "currency": "EUR"},
		"reference":   "metrics-order",
	}, newKey("metrics-create"))
	if createResp.Status != http.StatusCreated {
		t.Fatalf("create payment status = %d body=%s", createResp.Status, createResp.Body)
	}
	payment := decodePayment(t, createResp)

	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("metrics-auth"))
	if authResp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d body=%s", authResp.Status, authResp.Body)
	}
	captureResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/capture", nil, newKey("metrics-capture"))
	if captureResp.Status != http.StatusOK {
		t.Fatalf("capture status = %d body=%s", captureResp.Status, captureResp.Body)
	}

	resp := api.doNoAuth(http.MethodGet, "/metrics", nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("GET /metrics status = %d body=%s", resp.Status, resp.Body)
	}
	text := string(resp.Body)
	for _, want := range []string{
		`nexo_http_requests_total{`,
		`route="/v1/payments"`,
		`route="/v1/payments/{id}/authorize"`,
		`nexo_http_request_duration_seconds_bucket{`,
		`nexo_provider_requests_total{`,
		`operation="AUTHORIZE"`,
		`provider="stub"`,
		`outcome="SUCCEEDED"`,
		`nexo_provider_request_duration_seconds_bucket{`,
		`nexo_payments_status_total{status="CAPTURED"}`,
		`nexo_outbox_pending_events`,
		`nexo_internal_operation_duration_seconds_bucket{`,
		`operation="ledger.record_capture"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics output missing %s\n%s", want, text)
		}
	}
	for _, forbidden := range []string{payment.ID, tenantID, merchantID} {
		if strings.Contains(text, forbidden) {
			t.Errorf("metrics output leaked high-cardinality identifier %q\n%s", forbidden, text)
		}
	}
}

func TestMetricsReportUnknownPaymentsAndAsyncOperations(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID, "NEXO_STUB_AUTHORIZE_OUTCOME=UNKNOWN")
	merchantID := seedTenant(t, tenantID)

	createResp := api.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 3100, "currency": "EUR"},
		"reference":   "unknown-metrics",
	}, newKey("unknown-create"))
	if createResp.Status != http.StatusCreated {
		t.Fatalf("create payment status = %d body=%s", createResp.Status, createResp.Body)
	}
	payment := decodePayment(t, createResp)
	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("unknown-auth"))
	if authResp.Status != http.StatusAccepted && authResp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d body=%s", authResp.Status, authResp.Body)
	}

	resp := api.doNoAuth(http.MethodGet, "/metrics", nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("GET /metrics status = %d body=%s", resp.Status, resp.Body)
	}
	text := string(resp.Body)
	for _, want := range []string{
		`nexo_unknown_payments_total{provider="stub"}`,
		`nexo_async_operations_total{outcome="accepted"}`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics output missing %s\n%s", want, text)
		}
	}
	if authResp.Status == http.StatusAccepted {
		var problem map[string]any
		if err := json.Unmarshal(createResp.Body, &problem); err != nil {
			t.Fatalf("unexpected create response: %v", err)
		}
	}
	if strings.Contains(text, payment.ID) || strings.Contains(text, tenantID) {
		t.Errorf("metrics output leaked identifiers\n%s", text)
	}
}
