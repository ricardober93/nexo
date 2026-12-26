package integration

import (
	"encoding/json"
	"net/http"
	"testing"

	identityjwt "github.com/ricardober93/nexo/internal/identity/adapters/jwt"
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

	// Editing a DRAFT updates it in place without creating a new version.
	editDraftResp := api.do(http.MethodPatch, "/v1/routing/policies/"+draft.ID, map[string]any{"max_latency_p95_ms": 750})
	if editDraftResp.Status != http.StatusOK {
		t.Fatalf("edit draft status = %d body=%s", editDraftResp.Status, editDraftResp.Body)
	}
	validateResponse(t, http.MethodPatch, "/v1/routing/policies/{id}", editDraftResp)
	var editedDraft routingPolicyDTO
	if err := json.Unmarshal(editDraftResp.Body, &editedDraft); err != nil {
		t.Fatalf("decode edited draft: %v", err)
	}
	if editedDraft.ID != draft.ID || editedDraft.Version != 2 || editedDraft.Status != "DRAFT" ||
		editedDraft.Strategy != "LATENCY" || editedDraft.MinSuccessRate != 0.5 || editedDraft.MaxLatencyP95Ms != 750 {
		t.Fatalf("edited draft = %+v", editedDraft)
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

	// Editing an ACTIVE policy creates a new DRAFT version and leaves the
	// active version unchanged.
	editActiveResp := api.do(http.MethodPatch, "/v1/routing/policies/"+active.ID, map[string]any{"strategy": "SUCCESS_RATE"})
	if editActiveResp.Status != http.StatusCreated {
		t.Fatalf("edit active status = %d, want 201 body=%s", editActiveResp.Status, editActiveResp.Body)
	}
	validateResponse(t, http.MethodPatch, "/v1/routing/policies/{id}", editActiveResp)
	var forked routingPolicyDTO
	if err := json.Unmarshal(editActiveResp.Body, &forked); err != nil {
		t.Fatalf("decode forked policy: %v", err)
	}
	if forked.ID == active.ID || forked.Version != 3 || forked.Status != "DRAFT" || forked.Strategy != "SUCCESS_RATE" ||
		forked.MinSuccessRate != 0.5 || forked.MaxLatencyP95Ms != 750 || len(forked.AllowedProviders) != 1 {
		t.Fatalf("forked policy = %+v", forked)
	}
	activeAfterForkResp := api.do(http.MethodGet, "/v1/routing/policies?status=ACTIVE", nil)
	var activeAfterFork struct {
		Data []routingPolicyDTO `json:"data"`
	}
	if err := json.Unmarshal(activeAfterForkResp.Body, &activeAfterFork); err != nil {
		t.Fatalf("decode active after fork: %v", err)
	}
	if len(activeAfterFork.Data) != 1 || activeAfterFork.Data[0].ID != active.ID || activeAfterFork.Data[0].Strategy != "LATENCY" {
		t.Fatalf("active policy changed after fork: %+v", activeAfterFork.Data)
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

	// Copying from an existing version creates a new DRAFT with the same config
	// and allows overriding thresholds back to zero.
	copyResp := api.do(http.MethodPost, "/v1/routing/policies", map[string]any{
		"copy_from": draft.ID, "min_success_rate": 0, "max_latency_p95_ms": 0,
	})
	if copyResp.Status != http.StatusCreated {
		t.Fatalf("copy policy status = %d body=%s", copyResp.Status, copyResp.Body)
	}
	var copied routingPolicyDTO
	if err := json.Unmarshal(copyResp.Body, &copied); err != nil {
		t.Fatalf("decode copied policy: %v", err)
	}
	if copied.Version != 4 || copied.Status != "DRAFT" || copied.Strategy != "LATENCY" || len(copied.AllowedProviders) != 1 ||
		copied.MinSuccessRate != 0 || copied.MaxLatencyP95Ms != 0 {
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

func TestRoutingPolicyRBAC(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	issuer, jwksURL := newJWKSServer(t)
	api := startAPIRaw(t, tenantID,
		"NEXO_AUTH_ISSUER=nexo-test",
		"NEXO_AUTH_AUDIENCE=nexo-api",
		"NEXO_AUTH_JWKS_URL="+jwksURL,
		"NEXO_AUTH_DEV_MODE=false",
		"NEXO_PROVIDERS="+routingProvidersJSON(t, routingProvider("alpha-pay", sim.baseURL, 0, 0)),
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
	)
	merchantID := seedTenant(t, tenantID)
	adminToken := signTestToken(t, issuer, identityjwt.SignClaims{Subject: "admin-1", TenantID: tenantID, Roles: []string{"admin"}})
	operatorToken := signTestToken(t, issuer, identityjwt.SignClaims{Subject: "operator-1", TenantID: tenantID, Roles: []string{"operator"}})
	viewerToken := signTestToken(t, issuer, identityjwt.SignClaims{Subject: "viewer-1", TenantID: tenantID, Roles: []string{"viewer"}})

	merchantKey := createTestAPIKey(t, api, adminToken, merchantID, []string{"payments:read", "payments:write"})
	merchantCreate := api.doWithAPIKey(http.MethodPost, "/v1/routing/policies", map[string]any{"strategy": "LATENCY"}, merchantKey.Secret)
	if merchantCreate.Status != http.StatusForbidden {
		t.Fatalf("merchant key create policy status = %d, want 403 body=%s", merchantCreate.Status, merchantCreate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/routing/policies", merchantCreate)
	merchantList := api.doWithAPIKey(http.MethodGet, "/v1/routing/policies", nil, merchantKey.Secret)
	if merchantList.Status != http.StatusForbidden {
		t.Fatalf("merchant key list policies status = %d, want 403 body=%s", merchantList.Status, merchantList.Body)
	}
	merchantRouting := api.doWithAPIKey(http.MethodGet, "/v1/payments/pay_any/routing", nil, merchantKey.Secret)
	if merchantRouting.Status != http.StatusForbidden {
		t.Fatalf("merchant key routing decision status = %d, want 403 body=%s", merchantRouting.Status, merchantRouting.Body)
	}

	viewerList := api.doWithToken(http.MethodGet, "/v1/routing/policies", nil, viewerToken)
	if viewerList.Status != http.StatusOK {
		t.Fatalf("viewer list policies status = %d body=%s", viewerList.Status, viewerList.Body)
	}
	viewerCreate := api.doWithToken(http.MethodPost, "/v1/routing/policies", map[string]any{"strategy": "LATENCY"}, viewerToken)
	if viewerCreate.Status != http.StatusForbidden {
		t.Fatalf("viewer create policy status = %d, want 403 body=%s", viewerCreate.Status, viewerCreate.Body)
	}

	operatorCreate := api.doWithToken(http.MethodPost, "/v1/routing/policies", map[string]any{"strategy": "LATENCY"}, operatorToken)
	if operatorCreate.Status != http.StatusCreated {
		t.Fatalf("operator create policy status = %d body=%s", operatorCreate.Status, operatorCreate.Body)
	}
	var draft routingPolicyDTO
	if err := json.Unmarshal(operatorCreate.Body, &draft); err != nil {
		t.Fatalf("decode operator draft: %v", err)
	}
	operatorEdit := api.doWithToken(http.MethodPatch, "/v1/routing/policies/"+draft.ID, map[string]any{"max_latency_p95_ms": 100}, operatorToken)
	if operatorEdit.Status != http.StatusOK {
		t.Fatalf("operator edit policy status = %d body=%s", operatorEdit.Status, operatorEdit.Body)
	}
	operatorActivate := api.doWithToken(http.MethodPost, "/v1/routing/policies/"+draft.ID+"/activate", nil, operatorToken)
	if operatorActivate.Status != http.StatusOK {
		t.Fatalf("operator activate policy status = %d body=%s", operatorActivate.Status, operatorActivate.Body)
	}

	// An API key explicitly granted routing scopes can manage policies.
	routingKey := createTestAPIKey(t, api, adminToken, merchantID, []string{"routing:read", "routing:write"})
	keyCreate := api.doWithAPIKey(http.MethodPost, "/v1/routing/policies", map[string]any{"strategy": "COST"}, routingKey.Secret)
	if keyCreate.Status != http.StatusCreated {
		t.Fatalf("routing-scope key create status = %d body=%s", keyCreate.Status, keyCreate.Body)
	}
	keyList := api.doWithAPIKey(http.MethodGet, "/v1/routing/policies", nil, routingKey.Secret)
	if keyList.Status != http.StatusOK {
		t.Fatalf("routing-scope key list status = %d body=%s", keyList.Status, keyList.Body)
	}
}

func TestRoutingTenantIsolation(t *testing.T) {
	tenantA := uniqueTenantID(t)
	api, _, _ := startProviderAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)
	paymentA := createPayment(t, api, merchantA, 40000, "EUR", "order-routing-tenant-a")
	authorizePayment(t, api, paymentA.ID)
	listA := api.do(http.MethodGet, "/v1/routing/policies", nil)
	var policiesA struct {
		Data []routingPolicyDTO `json:"data"`
	}
	if err := json.Unmarshal(listA.Body, &policiesA); err != nil || len(policiesA.Data) == 0 {
		t.Fatalf("tenant A policies = %+v, err=%v", policiesA, err)
	}
	policyAID := policiesA.Data[0].ID

	tenantB := uniqueTenantID(t)
	merchantB := seedTenant(t, tenantB)
	tokenResp := api.doNoAuth(http.MethodPost, "/_dev/tokens", map[string]any{
		"tenant_id": tenantB, "subject": "dev-b", "roles": []string{"admin"},
	})
	if tokenResp.Status != http.StatusOK {
		t.Fatalf("mint tenant B token status = %d body=%s", tokenResp.Status, tokenResp.Body)
	}
	var tokenPayload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(tokenResp.Body, &tokenPayload); err != nil || tokenPayload.Token == "" {
		t.Fatalf("decode tenant B token: %v body=%s", err, tokenResp.Body)
	}
	createB := api.doWithTokenAndKey(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantB,
		"amount":      map[string]any{"minor_units": 40000, "currency": "EUR"},
		"reference":   "order-routing-tenant-b",
	}, tokenPayload.Token, newKey("tenant-b-create"))
	if createB.Status != http.StatusCreated {
		t.Fatalf("tenant B create payment status = %d body=%s", createB.Status, createB.Body)
	}
	paymentB := decodePayment(t, createB)
	authB := api.doWithTokenAndKey(http.MethodPost, "/v1/payments/"+paymentB.ID+"/authorize", nil, tokenPayload.Token, newKey("tenant-b-auth"))
	if authB.Status != http.StatusOK {
		t.Fatalf("tenant B authorize status = %d body=%s", authB.Status, authB.Body)
	}

	listB := api.doWithToken(http.MethodGet, "/v1/routing/policies", nil, tokenPayload.Token)
	if listB.Status != http.StatusOK {
		t.Fatalf("tenant B list policies status = %d body=%s", listB.Status, listB.Body)
	}
	var policiesB struct {
		Data []routingPolicyDTO `json:"data"`
	}
	if err := json.Unmarshal(listB.Body, &policiesB); err != nil {
		t.Fatalf("decode tenant B policies: %v", err)
	}
	if len(policiesB.Data) != 1 || policiesB.Data[0].ID == policyAID {
		t.Fatalf("tenant B policies = %+v, must be isolated from tenant A %s", policiesB.Data, policyAID)
	}
	crossRead := api.doWithToken(http.MethodGet, "/v1/payments/"+paymentA.ID+"/routing", nil, tokenPayload.Token)
	if crossRead.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant routing decision status = %d, want 404 body=%s", crossRead.Status, crossRead.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM routing_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantB, paymentA.ID); got != 0 {
		t.Fatalf("cross-tenant decision rows = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM routing_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantB, paymentB.ID); got != 1 {
		t.Fatalf("tenant B decision rows = %d, want 1", got)
	}
}
