package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestResolveUnknownAuthorizesFromProviderStatusWithSingleCharge(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t, routingProvider("alpha-pay", sim.baseURL, 0, 0))
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 70000, "EUR", "order-unknown-resolve")
	key := newKey("unknown-resolve")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, key)
	if resp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after lost response = %+v, want UNKNOWN", got)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	)
	waitFor(t, 10*time.Second, "unknown payment resolved to AUTHORIZED", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		attempt := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID)
		responseStatus := scalarInt(t, `SELECT response_status FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
		return status == "AUTHORIZED" && attempt == "SUCCEEDED" && responseStatus == http.StatusOK
	})

	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != 1 {
		t.Fatalf("attempts after resolution = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1 AND status = 'SUCCEEDED'`, payment.ID); got != 1 {
		t.Fatalf("external authorizations after resolution = %d, want 1", got)
	}
	if got := scalarString(t, `SELECT state FROM payments_provider_operations WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != "SUCCEEDED" {
		t.Fatalf("provider operation state = %s, want SUCCEEDED", got)
	}
	if got := scalarString(t, `SELECT convert_from(response_body, 'UTF8') FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); !strings.Contains(got, `"status":"AUTHORIZED"`) {
		t.Fatalf("stored response body = %s, want AUTHORIZED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.authorized.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("authorized events = %d, want 1", got)
	}

	replay := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, key)
	if replay.Status != http.StatusOK {
		t.Fatalf("replay after resolution status = %d, want 200 body=%s", replay.Status, replay.Body)
	}
	if got := decodePayment(t, replay); got.Status != "AUTHORIZED" {
		t.Fatalf("replay payment = %+v, want AUTHORIZED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 1 {
		t.Fatalf("external authorizations after replay = %d, want 1", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestResolveUnknownProviderNotFoundFailsPaymentAndAllowsRetry(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	alpha := routingProvider("alpha-pay", sim.baseURL, 0, 0)
	alpha.TimeoutMS = 100
	rawConfig := routingProvidersJSON(t, alpha)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation":  "AUTHORIZE",
		"mode":       "LATENCY",
		"remaining":  1,
		"latency_ms": 500,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 70000, "EUR", "order-unknown-not-processed")
	key := newKey("unknown-not-processed")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, key)
	if resp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after timeout = %+v, want UNKNOWN", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("external operations before resolution = %d, want 0", got)
	}

	startWorker(t,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	)
	waitFor(t, 10*time.Second, "unknown payment failed from NotFound evidence", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		attempt := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID)
		responseStatus := scalarInt(t, `SELECT response_status FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
		return status == "FAILED" && attempt == "FAILED" && responseStatus == http.StatusOK
	})
	if got := scalarString(t, `SELECT failure_class FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != "UNAVAILABLE" {
		t.Fatalf("attempt failure class = %q, want UNAVAILABLE", got)
	}
	if got := scalarString(t, `SELECT convert_from(response_body, 'UTF8') FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); !strings.Contains(got, `"status":"FAILED"`) {
		t.Fatalf("stored response body = %s, want FAILED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("external authorizations after NotFound resolution = %d, want 0", got)
	}

	// The failed payment stays terminal and cannot be re-authorized; a new
	// payment can be authorized safely without duplicating the failed attempt.
	reauthorize := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("unknown-reauthorize"))
	if reauthorize.Status != http.StatusConflict {
		t.Fatalf("re-authorize failed payment status = %d, want 409 body=%s", reauthorize.Status, reauthorize.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("external authorizations after re-authorize = %d, want 0", got)
	}
	next := createPayment(t, api, merchantID, 70000, "EUR", "order-unknown-retry")
	authorizePayment(t, api, next.ID)
}

func TestResolveUnknownConcurrentWorkersDoNotDuplicateResolution(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t, routingProvider("alpha-pay", sim.baseURL, 0, 0))
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 70000, "EUR", "order-unknown-concurrent")
	key := newKey("unknown-concurrent")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, key)
	if resp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", resp.Status, resp.Body)
	}
	workerEnv := []string{
		"NEXO_PROVIDERS=" + rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_RECOVERY_INTERVAL_MS=30",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	}
	workerA := startWorker(t, workerEnv...)
	workerB := startWorker(t, workerEnv...)
	waitFor(t, 10*time.Second, "unknown payment resolved once by concurrent workers", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		responseStatus := scalarInt(t, `SELECT response_status FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
		return status == "AUTHORIZED" && responseStatus == http.StatusOK
	})
	time.Sleep(300 * time.Millisecond)
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 1 {
		t.Fatalf("external authorizations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.authorized.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("authorized events = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_status_history WHERE tenant_id = $1 AND payment_id = $2 AND reason = 'recovery_authorization_succeeded'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("recovery history entries = %d, want 1", got)
	}
	if err := workerA.stop(); err != nil {
		t.Fatalf("worker A stop error = %v", err)
	}
	if err := workerB.stop(); err != nil {
		t.Fatalf("worker B stop error = %v", err)
	}
}

func TestWorkerAndAPIGracefulShutdown(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	worker := startWorker(t, "NEXO_RECOVERY_INTERVAL_MS=100000")
	time.Sleep(150 * time.Millisecond)
	start := time.Now()
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("worker shutdown took %s, want bounded by timeout", elapsed)
	}
	api.stop()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	if resp, err := client.Get(api.baseURL + "/readyz"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("API still accepted requests after graceful shutdown")
	}
}

func TestResolveUnknownCaptureFromProviderStatusPostsSingleLedgerEntry(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t, routingProvider("alpha-pay", sim.baseURL, 0, 0))
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
	)
	merchantID := seedTenant(t, tenantID)
	payment := createPayment(t, api, merchantID, 70000, "EUR", "order-unknown-capture")
	authorizePayment(t, api, payment.ID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "CAPTURE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "CAPTURE") })

	captureResp := api.do(http.MethodPost, "/v1/payments/"+payment.ID+"/capture", nil)
	if captureResp.Status != http.StatusAccepted {
		t.Fatalf("capture status = %d, want 202 body=%s", captureResp.Status, captureResp.Body)
	}
	if got := decodePayment(t, captureResp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after lost capture response = %+v, want UNKNOWN", got)
	}
	startWorker(t,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	)
	waitFor(t, 10*time.Second, "unknown capture resolved to CAPTURED", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		attempt := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND operation = 'CAPTURE'`, tenantID, payment.ID)
		entries := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'capture'`, tenantID, payment.ID)
		return status == "CAPTURED" && attempt == "SUCCEEDED" && entries == 1
	})
	time.Sleep(200 * time.Millisecond)
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'capture'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("capture ledger entries = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'CAPTURE' AND payment_id = $1`, payment.ID); got != 1 {
		t.Fatalf("external captures = %d, want 1", got)
	}
	// The stored authorization response is preserved while its lease is cleared.
	body := scalarString(t, `SELECT convert_from(response_body, 'UTF8') FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND resource_id = $2`, tenantID, payment.ID)
	if !strings.Contains(body, `"status":"AUTHORIZED"`) {
		t.Fatalf("stored authorization response = %s, want preserved AUTHORIZED", body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND resource_id = $2 AND owner_id = '' AND lease_expires_at IS NULL`, tenantID, payment.ID); got != 1 {
		t.Fatalf("authorization idempotency lease not cleared after capture resolution")
	}
}
