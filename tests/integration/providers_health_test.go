package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type providerHealthDTO struct {
	ProviderID       string  `json:"provider_id"`
	Healthy          bool    `json:"healthy"`
	BreakerState     string  `json:"breaker_state"`
	Reason           string  `json:"reason"`
	SuccessRate      float64 `json:"success_rate"`
	LatencyP95Ms     int     `json:"latency_p95_ms"`
	MetricsDefaulted bool    `json:"metrics_defaulted"`
}

func decodeProviderHealth(t *testing.T, resp apiResponse) []providerHealthDTO {
	t.Helper()
	var out []providerHealthDTO
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("decode provider health: %v; body=%s", err, resp.Body)
	}
	return out
}

func TestProvidersHealthShowsClosedAndOpenBreaker(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	rawConfig := routingProvidersJSON(t, routingProvider(providerID, sim.baseURL, 0, 0))
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+rawConfig,
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_ROUTING_BREAKER_FAILURES=3",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
	)
	merchantID := seedTenant(t, tenantID)

	resp := api.do(http.MethodGet, "/v1/providers/health", nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("providers health status = %d, body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/providers/health", resp)
	health := decodeProviderHealth(t, resp)
	if len(health) == 0 {
		t.Fatal("providers health returned no providers")
	}
	provider := health[0]
	if provider.ProviderID != providerID || !provider.Healthy || provider.BreakerState != "CLOSED" || provider.Reason == "" {
		t.Fatalf("initial provider health = %+v, want healthy CLOSED %s with reason", provider, providerID)
	}

	sim.setFault(t, providerID, map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "UNAVAILABLE",
		"remaining": 20,
	})
	t.Cleanup(func() { sim.clearFault(t, providerID, "AUTHORIZE") })
	for i := 0; i < 3; i++ {
		payment := createPayment(t, api, merchantID, 1000, "EUR", "breaker-open")
		auth := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("breaker-auth"))
		if auth.Status != http.StatusOK && auth.Status != http.StatusAccepted {
			t.Fatalf("authorize %d status = %d, want 200 or 202; body=%s", i, auth.Status, auth.Body)
		}
	}

	openResp := api.do(http.MethodGet, "/v1/providers/health", nil)
	if openResp.Status != http.StatusOK {
		t.Fatalf("providers health after failures status = %d, body=%s", openResp.Status, openResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/providers/health", openResp)
	opened := decodeProviderHealth(t, openResp)
	if len(opened) == 0 {
		t.Fatal("providers health after failures returned no providers")
	}
	if opened[0].Healthy || opened[0].BreakerState != "OPEN" || opened[0].ProviderID != providerID {
		t.Fatalf("provider health after failures = %+v, want OPEN and unhealthy %s", opened[0], providerID)
	}
	if !strings.Contains(opened[0].Reason, "Circuit breaker abierto") {
		t.Fatalf("open breaker reason = %q, want explanation", opened[0].Reason)
	}
}
