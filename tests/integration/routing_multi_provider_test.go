package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ricardober93/nexo/internal/providers"
)

func routingProvider(providerID, baseURL string, costFixed int64, costBps int64) providers.ProviderConfig {
	return providers.ProviderConfig{
		ID:        providerID,
		BaseURL:   baseURL,
		TimeoutMS: 5000,
		Capabilities: providers.Capabilities{
			ProviderID:     providerID,
			Currencies:     []string{"EUR", "USD"},
			Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
			MinAmountMinor: 1,
			MaxAmountMinor: 1_000_000_000_000,
			CostFixedMinor: costFixed,
			CostBps:        costBps,
		},
	}
}

func routingProvidersJSON(t *testing.T, configs ...providers.ProviderConfig) string {
	t.Helper()
	raw, err := json.Marshal(configs)
	if err != nil {
		t.Fatalf("marshal provider configs: %v", err)
	}
	return string(raw)
}

func TestRoutingMultiProviderDeterministicAndOperationsFollowAuthorization(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 100, 0),
		routingProvider("beta-pay", sim.baseURL, 10, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
	)
	merchantID := seedTenant(t, tenantID)

	payment := createPayment(t, api, merchantID, 50000, "EUR", "order-routing-multi-1")
	authorizePayment(t, api, payment.ID)
	decision := routingDecisionFor(t, api, payment.ID)
	if decision.ProviderID != "beta-pay" || len(decision.Ranked) != 2 || decision.Ranked[0] != "beta-pay" || decision.Ranked[1] != "alpha-pay" {
		t.Fatalf("decision = %+v, want beta-pay ranked first by cost", decision)
	}
	if !strings.Contains(decision.Explanation, "defaults [alpha-pay,beta-pay] (no traffic in window)") {
		t.Fatalf("explanation = %q, want no-traffic defaults note", decision.Explanation)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'AUTHORIZE' AND payment_id = $2`, "beta-pay", payment.ID); got != 1 {
		t.Fatalf("beta authorize operations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, "alpha-pay", payment.ID); got != 0 {
		t.Fatalf("alpha operations for routed payment = %d, want 0", got)
	}

	// Capture, cancel and refund use the provider of the authorization.
	captureResp := api.do(http.MethodPost, "/v1/payments/"+payment.ID+"/capture", nil)
	if captureResp.Status != http.StatusOK {
		t.Fatalf("capture status = %d body=%s", captureResp.Status, captureResp.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'CAPTURE' AND payment_id = $2`, "beta-pay", payment.ID); got != 1 {
		t.Fatalf("beta capture operations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, "alpha-pay", payment.ID); got != 0 {
		t.Fatalf("alpha operations after capture = %d, want 0", got)
	}
	if got := scalarString(t, `SELECT provider_id FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND operation = 'CAPTURE'`, tenantID, payment.ID); got != "beta-pay" {
		t.Fatalf("capture attempt provider = %q, want beta-pay", got)
	}

	refundResp := postRefund(t, api, payment.ID, newKey("routing-multi-refund"), 20000, "routing refund")
	if refundResp.Status != http.StatusCreated {
		t.Fatalf("refund status = %d body=%s", refundResp.Status, refundResp.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'REFUND' AND payment_id = $2`, "beta-pay", payment.ID); got != 1 {
		t.Fatalf("beta refund operations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, "alpha-pay", payment.ID); got != 0 {
		t.Fatalf("alpha operations after refund = %d, want 0", got)
	}

	cancelPayment := createPayment(t, api, merchantID, 50000, "EUR", "order-routing-multi-2")
	authorizePayment(t, api, cancelPayment.ID)
	cancelResp := api.do(http.MethodPost, "/v1/payments/"+cancelPayment.ID+"/cancel", nil)
	if cancelResp.Status != http.StatusOK {
		t.Fatalf("cancel status = %d body=%s", cancelResp.Status, cancelResp.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'CANCEL' AND payment_id = $2`, "beta-pay", cancelPayment.ID); got != 1 {
		t.Fatalf("beta cancel operations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, "alpha-pay", cancelPayment.ID); got != 0 {
		t.Fatalf("alpha operations after cancel = %d, want 0", got)
	}

	// Same input and snapshot selects the same provider and decisions use real IDs.
	third := createPayment(t, api, merchantID, 50000, "EUR", "order-routing-multi-3")
	authorizePayment(t, api, third.ID)
	thirdDecision := routingDecisionFor(t, api, third.ID)
	if thirdDecision.ProviderID != "beta-pay" || len(thirdDecision.Ranked) != 2 || thirdDecision.Ranked[0] != "beta-pay" {
		t.Fatalf("third decision = %+v, want deterministic beta-pay", thirdDecision)
	}
	if got := scalarInt(t, `SELECT count(*) FROM routing_decisions WHERE tenant_id = $1`, tenantID); got != 3 {
		t.Fatalf("routing decisions = %d, want 3", got)
	}
	if got := scalarInt(t, `SELECT count(DISTINCT id) FROM routing_decisions WHERE tenant_id = $1`, tenantID); got != 3 {
		t.Fatalf("distinct routing decision ids = %d, want 3", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM routing_decisions WHERE tenant_id = $1 AND operation = 'AUTHORIZE'`, tenantID); got != 3 {
		t.Fatalf("authorize decisions = %d, want 3", got)
	}
}

func routingDecisionFor(t *testing.T, api *apiClient, paymentID string) routingDecisionDTO {
	t.Helper()
	resp := api.do(http.MethodGet, "/v1/payments/"+paymentID+"/routing", nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("get routing status = %d body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/routing", resp)
	var decision routingDecisionDTO
	if err := json.Unmarshal(resp.Body, &decision); err != nil {
		t.Fatalf("decode routing decision: %v", err)
	}
	return decision
}

func TestRoutingObservedHealthCircuitBreakerAndDefaults(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	rawConfig := routingProvidersJSON(t,
		routingProvider("alpha-pay", sim.baseURL, 0, 0),
		routingProvider("beta-pay", sim.baseURL, 0, 0),
	)
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_ROUTING_HEALTH_WINDOW_MS=60000",
		"NEXO_ROUTING_BREAKER_FAILURES=2",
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

	first := createPayment(t, api, merchantID, 40000, "EUR", "order-routing-breaker-1")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+first.ID+"/authorize", nil, newKey("breaker-auth-1"))
	if resp.Status != http.StatusOK || decodePayment(t, resp).Status != "AUTHORIZED" {
		t.Fatalf("first authorize status = %d body=%s, want AUTHORIZED via failover", resp.Status, resp.Body)
	}
	firstDecision := routingDecisionFor(t, api, first.ID)
	if firstDecision.ProviderID != "alpha-pay" {
		t.Fatalf("first decision = %+v, want alpha-pay tie-break", firstDecision)
	}
	if !strings.Contains(firstDecision.Explanation, "defaults [alpha-pay,beta-pay] (no traffic in window)") {
		t.Fatalf("first explanation = %q, want no-traffic defaults note", firstDecision.Explanation)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'alpha-pay' AND status = 'FAILED' AND failure_class = 'UNAVAILABLE'`, tenantID, first.ID); got != 1 {
		t.Fatalf("first alpha failed attempts = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'beta-pay' AND status = 'SUCCEEDED'`, tenantID, first.ID); got != 1 {
		t.Fatalf("first beta succeeded attempts = %d, want 1", got)
	}

	second := createPayment(t, api, merchantID, 40000, "EUR", "order-routing-breaker-2")
	resp = api.doIdempotent(http.MethodPost, "/v1/payments/"+second.ID+"/authorize", nil, newKey("breaker-auth-2"))
	if resp.Status != http.StatusOK || decodePayment(t, resp).Status != "AUTHORIZED" {
		t.Fatalf("second authorize status = %d body=%s, want AUTHORIZED via failover", resp.Status, resp.Body)
	}

	// The second observed failure opens alpha-pay's breaker; routing excludes it.
	third := createPayment(t, api, merchantID, 40000, "EUR", "order-routing-breaker-3")
	resp = api.doIdempotent(http.MethodPost, "/v1/payments/"+third.ID+"/authorize", nil, newKey("breaker-auth-3"))
	if resp.Status != http.StatusOK {
		t.Fatalf("third authorize status = %d body=%s", resp.Status, resp.Body)
	}
	if payment := decodePayment(t, resp); payment.Status != "AUTHORIZED" {
		t.Fatalf("third payment = %+v, want AUTHORIZED on beta-pay", payment)
	}
	thirdDecision := routingDecisionFor(t, api, third.ID)
	if thirdDecision.ProviderID != "beta-pay" || len(thirdDecision.Ranked) != 1 || thirdDecision.Ranked[0] != "beta-pay" {
		t.Fatalf("third decision = %+v, want beta-pay only", thirdDecision)
	}
	circuitOpen := false
	for _, excluded := range thirdDecision.Excluded {
		if excluded.ProviderID == "alpha-pay" && excluded.Reason == "circuit_open" {
			circuitOpen = true
		}
	}
	if !circuitOpen {
		t.Fatalf("third decision exclusions = %+v, want alpha-pay circuit_open", thirdDecision.Excluded)
	}
	for _, paymentID := range []string{first.ID, second.ID} {
		if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'alpha-pay' AND status = 'FAILED'`, tenantID, paymentID); got != 1 {
			t.Fatalf("alpha failed attempts for %s = %d, want 1", paymentID, got)
		}
		if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'beta-pay' AND status = 'SUCCEEDED'`, tenantID, paymentID); got != 1 {
			t.Fatalf("beta succeeded attempts for %s = %d, want 1", paymentID, got)
		}
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'alpha-pay'`, tenantID, third.ID); got != 0 {
		t.Fatalf("alpha attempts for breaker-excluded payment = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND provider_id = 'beta-pay' AND status = 'SUCCEEDED'`, tenantID, third.ID); got != 1 {
		t.Fatalf("beta succeeded attempts for third payment = %d, want 1", got)
	}
}
