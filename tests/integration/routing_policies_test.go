package integration

import (
	"encoding/json"
	"net/http"
	"testing"
)

type routingPolicyDTO struct {
	ID               string   `json:"id"`
	Version          int      `json:"version"`
	Status           string   `json:"status"`
	Strategy         string   `json:"strategy"`
	AllowedProviders []string `json:"allowed_providers"`
	MinSuccessRate   float64  `json:"min_success_rate"`
	MaxLatencyP95Ms  int      `json:"max_latency_p95_ms"`
	CreatedAt        string   `json:"created_at"`
	ActivatedAt      *string  `json:"activated_at"`
}

func TestRoutingPolicyLifecycleAndDecisionVersioning(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	first := createPayment(t, api, merchantID, 30000, "EUR", "order-routing-policy-1")
	authorizePayment(t, api, first.ID)
	firstRouting := api.do(http.MethodGet, "/v1/payments/"+first.ID+"/routing", nil)
	var firstDecision routingDecisionDTO
	if err := json.Unmarshal(firstRouting.Body, &firstDecision); err != nil {
		t.Fatalf("decode first decision: %v", err)
	}
	if firstDecision.PolicyVersion != 1 {
		t.Fatalf("first decision policy version = %d, want 1", firstDecision.PolicyVersion)
	}

	createResp := api.do(http.MethodPost, "/v1/routing/policies", map[string]any{
		"strategy": "LATENCY", "allowed_providers": []string{providerID},
		"min_success_rate": 0.5, "max_latency_p95_ms": 500,
	})
	if createResp.Status != http.StatusCreated {
		t.Fatalf("create policy status = %d body=%s", createResp.Status, createResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/routing/policies", createResp)
	var draft routingPolicyDTO
	if err := json.Unmarshal(createResp.Body, &draft); err != nil {
		t.Fatalf("decode draft policy: %v", err)
	}
	if draft.Status != "DRAFT" || draft.Version != 2 || draft.Strategy != "LATENCY" {
		t.Fatalf("draft policy = %+v", draft)
	}

	activateResp := api.do(http.MethodPost, "/v1/routing/policies/"+draft.ID+"/activate", nil)
	if activateResp.Status != http.StatusOK {
		t.Fatalf("activate policy status = %d body=%s", activateResp.Status, activateResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/routing/policies/{id}/activate", activateResp)
	var active routingPolicyDTO
	if err := json.Unmarshal(activateResp.Body, &active); err != nil {
		t.Fatalf("decode active policy: %v", err)
	}
	if active.Status != "ACTIVE" || active.ActivatedAt == nil || active.Version != 2 {
		t.Fatalf("active policy = %+v", active)
	}
	listResp := api.do(http.MethodGet, "/v1/routing/policies?status=ACTIVE", nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("list active policies status = %d body=%s", listResp.Status, listResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/routing/policies", listResp)
	var list struct {
		Data []routingPolicyDTO `json:"data"`
	}
	if err := json.Unmarshal(listResp.Body, &list); err != nil {
		t.Fatalf("decode policy list: %v", err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != draft.ID {
		t.Fatalf("active policies = %+v, want draft %s", list.Data, draft.ID)
	}
	allResp := api.do(http.MethodGet, "/v1/routing/policies", nil)
	var all struct {
		Data []routingPolicyDTO `json:"data"`
	}
	if err := json.Unmarshal(allResp.Body, &all); err != nil {
		t.Fatalf("decode all policies: %v", err)
	}
	statuses := map[int]string{}
	for _, p := range all.Data {
		statuses[p.Version] = p.Status
	}
	if statuses[1] != "ARCHIVED" || statuses[2] != "ACTIVE" {
		t.Fatalf("policy versions = %+v, want v1 archived v2 active", statuses)
	}

	second := createPayment(t, api, merchantID, 30000, "EUR", "order-routing-policy-2")
	authorizePayment(t, api, second.ID)
	secondRouting := api.do(http.MethodGet, "/v1/payments/"+second.ID+"/routing", nil)
	var secondDecision routingDecisionDTO
	if err := json.Unmarshal(secondRouting.Body, &secondDecision); err != nil {
		t.Fatalf("decode second decision: %v", err)
	}
	if secondDecision.PolicyVersion != 2 {
		t.Fatalf("second decision policy version = %d, want 2", secondDecision.PolicyVersion)
	}
	// Historical decision keeps its original policy version.
	firstRoutingAgain := api.do(http.MethodGet, "/v1/payments/"+first.ID+"/routing", nil)
	var historical routingDecisionDTO
	if err := json.Unmarshal(firstRoutingAgain.Body, &historical); err != nil {
		t.Fatalf("decode historical decision: %v", err)
	}
	if historical.PolicyVersion != 1 || historical.PolicyID != firstDecision.PolicyID {
		t.Fatalf("historical decision = %+v, want unchanged v1", historical)
	}

	// Copying from an existing version creates a new DRAFT with the same config.
	copyResp := api.do(http.MethodPost, "/v1/routing/policies", map[string]any{"copy_from": draft.ID})
	if copyResp.Status != http.StatusCreated {
		t.Fatalf("copy policy status = %d body=%s", copyResp.Status, copyResp.Body)
	}
	var copied routingPolicyDTO
	if err := json.Unmarshal(copyResp.Body, &copied); err != nil {
		t.Fatalf("decode copied policy: %v", err)
	}
	if copied.Version != 3 || copied.Status != "DRAFT" || copied.Strategy != "LATENCY" || len(copied.AllowedProviders) != 1 {
		t.Fatalf("copied policy = %+v", copied)
	}

	// Validation rejects unsupported strategies and thresholds.
	invalidResp := api.do(http.MethodPost, "/v1/routing/policies", map[string]any{"strategy": "RANDOM"})
	if invalidResp.Status != http.StatusBadRequest {
		t.Fatalf("invalid strategy status = %d, want 400 body=%s", invalidResp.Status, invalidResp.Body)
	}
	invalidThreshold := api.do(http.MethodPost, "/v1/routing/policies", map[string]any{"strategy": "COST", "min_success_rate": 2})
	if invalidThreshold.Status != http.StatusBadRequest {
		t.Fatalf("invalid threshold status = %d, want 400 body=%s", invalidThreshold.Status, invalidThreshold.Body)
	}
}
