package integration

import (
	"net/http"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func TestResilienceSafeFailoverRecordsAttemptsAndReason(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "UNAVAILABLE",
		"remaining": 10,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-resilience-failover")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("failover-auth"))
	if resp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", resp)
	if got := decodePayment(t, resp); got.Status != "AUTHORIZED" {
		t.Fatalf("payment after failover = %+v, want AUTHORIZED", got)
	}
	attempts := listAttempts(t, api, payment.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts after failover = %+v, want 2", attempts)
	}
	if attempts[0].ProviderID != "alpha-pay" || attempts[0].Status != "FAILED" || attempts[0].FailureClass != "UNAVAILABLE" {
		t.Fatalf("first attempt = %+v, want alpha FAILED UNAVAILABLE", attempts[0])
	}
	if attempts[1].ProviderID != "beta-pay" || attempts[1].Status != "SUCCEEDED" || attempts[1].ProviderReference == "" {
		t.Fatalf("second attempt = %+v, want beta SUCCEEDED", attempts[1])
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_provider_operations WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'alpha-pay' AND state = 'FAILED' AND error_class = 'UNAVAILABLE'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("alpha provider operations = %d, want 1 FAILED UNAVAILABLE", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_provider_operations WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'beta-pay' AND state = 'SUCCEEDED'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("beta provider operations = %d, want 1 SUCCEEDED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_status_history WHERE tenant_id = $1 AND payment_id = $2 AND reason = 'authorization_failover_from_alpha-pay_no_effect'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("failover history records = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'beta-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 1 {
		t.Fatalf("beta external authorizations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("alpha external authorizations = %d, want 0 (unavailable before execution)", got)
	}
	decision := routingDecisionFor(t, api, payment.ID)
	if decision.ProviderID != "alpha-pay" || len(decision.Ranked) != 2 || decision.Ranked[1] != "beta-pay" {
		t.Fatalf("routing decision = %+v, want alpha ranked before beta", decision)
	}
}

func TestResilienceUnknownOutcomeBlocksFailover(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=3",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-resilience-unknown")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("unknown-auth"))
	if resp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "UNKNOWN" {
		t.Fatalf("payment = %+v, want UNKNOWN", got)
	}
	attempts := listAttempts(t, api, payment.ID)
	if len(attempts) != 1 || attempts[0].ProviderID != "alpha-pay" || attempts[0].Status != "UNKNOWN" {
		t.Fatalf("attempts after unknown = %+v, want single alpha UNKNOWN", attempts)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'beta-pay'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("beta attempts after unknown = %d, want 0 (no failover)", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'beta-pay' AND operation = 'AUTHORIZE' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("beta external authorizations after unknown = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1 AND status = 'SUCCEEDED'`, payment.ID); got != 1 {
		t.Fatalf("alpha external authorizations after unknown = %d, want 1 (single charge)", got)
	}
}

func TestResilienceTimeoutAfterSendIsUnknownWithoutFailover(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	alpha := routingProvider("alpha-pay", sim.baseURL, 0, 0)
	alpha.TimeoutMS = 100
	beta := routingProvider("beta-pay", sim.baseURL, 0, 0)
	rawConfig := routingProvidersJSON(t, alpha, beta)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=3",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation":  "AUTHORIZE",
		"mode":       "LATENCY",
		"remaining":  1,
		"latency_ms": 500,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-resilience-timeout")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("timeout-auth"))
	if resp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after timeout = %+v, want UNKNOWN", got)
	}
	attempts := listAttempts(t, api, payment.ID)
	if len(attempts) != 1 || attempts[0].ProviderID != "alpha-pay" || attempts[0].Status != "UNKNOWN" || attempts[0].FailureClass != "UNKNOWN_OUTCOME" {
		t.Fatalf("attempts after timeout = %+v, want single alpha UNKNOWN", attempts)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'beta-pay' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("beta external operations after timeout = %d, want 0 (no failover)", got)
	}
}

func TestResilienceCircuitBreakerOpensAndExcludesProvider(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_ROUTING_BREAKER_FAILURES=1",
		"NEXO_ROUTING_BREAKER_OPEN_MS=60000",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "UNAVAILABLE",
		"remaining": 10,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	first := createPayment(t, api, merchantID, 40000, "EUR", "order-resilience-breaker-1")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+first.ID+"/authorize", nil, newKey("breaker-res-1"))
	if resp.Status != http.StatusOK || decodePayment(t, resp).Status != "AUTHORIZED" {
		t.Fatalf("first authorize status = %d body=%s, want failover AUTHORIZED", resp.Status, resp.Body)
	}
	metrics := api.doNoAuth(http.MethodGet, "/metrics", nil)
	if metrics.Status != http.StatusOK {
		t.Fatalf("metrics status = %d body=%s", metrics.Status, metrics.Body)
	}
	body := string(metrics.Body)
	if !regexp.MustCompile(`nexo_provider_circuit_state\{provider_id="alpha-pay"\} 2`).MatchString(body) {
		t.Fatalf("metrics missing open breaker for alpha-pay:\n%s", body)
	}
	if !regexp.MustCompile(`nexo_provider_circuit_healthy\{provider_id="alpha-pay"\} 0`).MatchString(body) {
		t.Fatalf("metrics missing unhealthy alpha-pay:\n%s", body)
	}

	second := createPayment(t, api, merchantID, 40000, "EUR", "order-resilience-breaker-2")
	resp = api.doIdempotent(http.MethodPost, "/v1/payments/"+second.ID+"/authorize", nil, newKey("breaker-res-2"))
	if resp.Status != http.StatusOK || decodePayment(t, resp).Status != "AUTHORIZED" {
		t.Fatalf("second authorize status = %d body=%s, want AUTHORIZED on beta", resp.Status, resp.Body)
	}
	decision := routingDecisionFor(t, api, second.ID)
	if decision.ProviderID != "beta-pay" || len(decision.Ranked) != 1 || decision.Ranked[0] != "beta-pay" {
		t.Fatalf("second decision = %+v, want beta-pay only", decision)
	}
	excludedAlpha := false
	for _, excluded := range decision.Excluded {
		if excluded.ProviderID == "alpha-pay" && excluded.Reason == "circuit_open" {
			excludedAlpha = true
		}
	}
	if !excludedAlpha {
		t.Fatalf("second decision exclusions = %+v, want alpha circuit_open", decision.Excluded)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'alpha-pay'`, tenantID, second.ID); got != 0 {
		t.Fatalf("alpha attempts for breaker-open payment = %d, want 0", got)
	}
}

func TestResilienceBulkheadLimitsConcurrency(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_BULKHEAD_MAX_CONCURRENT=1",
		"NEXO_PROVIDER_BULKHEAD_MAX_WAIT_MS=0",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation":  "AUTHORIZE",
		"mode":       "LATENCY",
		"remaining":  1,
		"latency_ms": 400,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	first := createPayment(t, api, merchantID, 40000, "EUR", "order-resilience-bulkhead-1")
	second := createPayment(t, api, merchantID, 40000, "EUR", "order-resilience-bulkhead-2")
	results := doConcurrently(api, []requestSpec{
		{method: http.MethodPost, path: "/v1/payments/" + first.ID + "/authorize", headers: map[string]string{"Idempotency-Key": newKey("bulkhead-1")}},
		{method: http.MethodPost, path: "/v1/payments/" + second.ID + "/authorize", headers: map[string]string{"Idempotency-Key": newKey("bulkhead-2")}},
	})
	for i, result := range results {
		if result.err != nil {
			t.Fatalf("concurrent authorize %d error: %v", i, result.err)
		}
		if result.resp.Status != http.StatusOK {
			t.Fatalf("concurrent authorize %d status = %d body=%s", i, result.resp.Status, result.resp.Body)
		}
		if payment := decodePayment(t, result.resp); payment.Status != "AUTHORIZED" {
			t.Fatalf("concurrent payment %d = %+v, want AUTHORIZED", i, payment)
		}
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND status = 'SUCCEEDED'`, tenantID); got != 1 {
		t.Fatalf("alpha succeeded attempts = %d, want 1 (bulkhead max 1)", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND provider_id = 'beta-pay' AND operation = 'AUTHORIZE' AND status = 'SUCCEEDED'`, tenantID); got != 1 {
		t.Fatalf("beta succeeded attempts = %d, want 1 (failover after bulkhead)", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND status = 'FAILED' AND failure_class = 'UNAVAILABLE'`, tenantID); got != 1 {
		t.Fatalf("alpha failed attempts = %d, want 1", got)
	}
	metrics := api.doNoAuth(http.MethodGet, "/metrics", nil)
	if metrics.Status != http.StatusOK {
		t.Fatalf("metrics status = %d body=%s", metrics.Status, metrics.Body)
	}
	re := regexp.MustCompile(`nexo_provider_calls_rejected_total\{provider_id="alpha-pay"\} (\d+)`)
	match := re.FindStringSubmatch(string(metrics.Body))
	if len(match) != 2 {
		t.Fatalf("metrics missing rejected calls for alpha-pay:\n%s", metrics.Body)
	}
	rejected, err := strconv.Atoi(match[1])
	if err != nil || rejected < 1 {
		t.Fatalf("rejected calls for alpha-pay = %q, want >= 1", match[1])
	}
}

func TestResilienceExhaustedCandidatesFailWithAttemptDetails(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	for _, provider := range []string{"alpha-pay", "beta-pay"} {
		provider := provider
		sim.setFault(t, provider, map[string]any{
			"operation": "AUTHORIZE",
			"mode":      "UNAVAILABLE",
			"remaining": 10,
		})
		t.Cleanup(func() { sim.clearFault(t, provider, "AUTHORIZE") })
	}

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-resilience-exhausted")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("exhausted-auth"))
	if resp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "FAILED" {
		t.Fatalf("payment = %+v, want FAILED", got)
	}
	attempts := listAttempts(t, api, payment.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %+v, want 2", attempts)
	}
	for i, provider := range []string{"alpha-pay", "beta-pay"} {
		if attempts[i].ProviderID != provider || attempts[i].Status != "FAILED" || attempts[i].FailureClass != "UNAVAILABLE" {
			t.Fatalf("attempt %d = %+v, want %s FAILED UNAVAILABLE", i, attempts[i], provider)
		}
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("external operations = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.failed.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("failed events = %d, want 1", got)
	}
}

func TestResilienceDefinitiveDeclineDoesNotFailover(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=3",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DECLINE",
		"remaining": 1,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-resilience-declined")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("declined-auth"))
	if resp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "FAILED" {
		t.Fatalf("payment = %+v, want FAILED", got)
	}
	attempts := listAttempts(t, api, payment.ID)
	if len(attempts) != 1 || attempts[0].ProviderID != "alpha-pay" || attempts[0].Status != "FAILED" || attempts[0].FailureClass != "DECLINED" {
		t.Fatalf("attempts = %+v, want single alpha FAILED DECLINED", attempts)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'beta-pay'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("beta attempts = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'beta-pay' AND payment_id = $1`, payment.ID); got != 0 {
		t.Fatalf("beta external operations = %d, want 0", got)
	}
}

func TestResilienceClientCancellationLeavesRecoverableOperation(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t, routingProvider("alpha-pay", sim.baseURL, 0, 0))
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_IDEMPOTENCY_LEASE_MS=100",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
	)
	merchantID := seedTenant(t, tenantID)
	sim.setFault(t, "alpha-pay", map[string]any{
		"operation":  "AUTHORIZE",
		"mode":       "LATENCY",
		"remaining":  1,
		"latency_ms": 500,
	})
	t.Cleanup(func() { sim.clearFault(t, "alpha-pay", "AUTHORIZE") })

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-resilience-cancel")
	key := newKey("cancel-auth")
	req, err := http.NewRequest(http.MethodPost, api.baseURL+"/v1/payments/"+payment.ID+"/authorize", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+api.token)
	req.Header.Set("Idempotency-Key", key)
	client := &http.Client{Timeout: 80 * time.Millisecond}
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("authorize unexpectedly completed with status %d", resp.StatusCode)
	}

	// The API must not leave the payment blocked: the worker recovers the
	// idempotency lease and resolves it with the same provider key.
	startWorker(t,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	)
	waitFor(t, 10*time.Second, "canceled authorization recovered to AUTHORIZED", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		responseStatus := scalarInt(t, `SELECT response_status FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
		return status == "AUTHORIZED" && responseStatus == http.StatusOK
	})
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = 'alpha-pay' AND operation = 'AUTHORIZE' AND payment_id = $1 AND status = 'SUCCEEDED'`, payment.ID); got != 1 {
		t.Fatalf("external authorizations = %d, want 1", got)
	}
}
