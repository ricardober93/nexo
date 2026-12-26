package integration

import (
	"encoding/json"
	"net/http"
	"testing"
)

type routingDecisionDTO struct {
	ProviderID    string   `json:"provider_id"`
	PolicyID      string   `json:"policy_id"`
	PolicyVersion int      `json:"policy_version"`
	Ranked        []string `json:"ranked"`
	Excluded      []struct {
		ProviderID string `json:"ProviderID"`
		Reason     string `json:"Reason"`
	} `json:"excluded"`
	Explanation string `json:"explanation"`
}

func TestRoutingAuthorizeRecordsDecisionAndNoEligible(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	first := createPayment(t, api, merchantID, 50000, "EUR", "order-routing-1")
	authorizePayment(t, api, first.ID)
	second := createPayment(t, api, merchantID, 50000, "EUR", "order-routing-2")
	authorizePayment(t, api, second.ID)

	for _, payment := range []paymentDTO{first, second} {
		resp := api.do(http.MethodGet, "/v1/payments/"+payment.ID+"/routing", nil)
		if resp.Status != http.StatusOK {
			t.Fatalf("get routing status = %d body=%s", resp.Status, resp.Body)
		}
		validateResponse(t, http.MethodGet, "/v1/payments/{id}/routing", resp)
		var decision routingDecisionDTO
		if err := json.Unmarshal(resp.Body, &decision); err != nil {
			t.Fatalf("decode routing decision: %v", err)
		}
		if decision.ProviderID != providerID || decision.PolicyVersion != 1 || len(decision.Ranked) != 1 || decision.Ranked[0] != providerID || decision.Explanation == "" {
			t.Fatalf("routing decision = %+v, want %s with policy v1", decision, providerID)
		}
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'AUTHORIZE' AND payment_id = $2`, providerID, first.ID); got != 1 {
		t.Fatalf("provider authorize operations = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM routing_decisions WHERE tenant_id = $1 AND selected_provider_id = $2`, tenantID, providerID); got != 2 {
		t.Fatalf("routing decisions = %d, want 2", got)
	}

	// No eligible provider: currency not supported by any configured provider.
	unsupported := createPayment(t, api, merchantID, 1000, "JPY", "order-routing-unsupported")
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+unsupported.ID+"/authorize", nil, newKey("routing-unsupported"))
	if resp.Status != http.StatusConflict {
		t.Fatalf("unsupported authorize status = %d, want 409 body=%s", resp.Status, resp.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, providerID, unsupported.ID); got != 0 {
		t.Fatalf("provider calls for unsupported payment = %d, want 0", got)
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, unsupported.ID); got != "CREATED" {
		t.Fatalf("unsupported payment status = %s, want CREATED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM routing_decisions WHERE tenant_id = $1 AND payment_id = $2 AND selected_provider_id = '' AND operation = 'AUTHORIZE'`, tenantID, unsupported.ID); got != 1 {
		t.Fatalf("persisted no-eligible decisions = %d, want 1", got)
	}
	if explanation := scalarString(t, `SELECT explanation FROM routing_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantID, unsupported.ID); explanation == "" {
		t.Fatal("no-eligible decision explanation is empty")
	}
}
