package integration

import (
	"encoding/json"
	"net/http"
	"testing"

	identityjwt "github.com/ricardober93/nexo/internal/identity/adapters/jwt"
)

type riskRuleTestDTO struct {
	ID            string `json:"id"`
	Type          string `json:"type"`
	Threshold     int64  `json:"threshold,omitempty"`
	WindowSeconds int    `json:"window_seconds,omitempty"`
	MerchantID    string `json:"merchant_id,omitempty"`
}

type riskPolicyTestDTO struct {
	ID          string            `json:"id"`
	Version     int               `json:"version"`
	Status      string            `json:"status"`
	Rules       []riskRuleTestDTO `json:"rules"`
	CreatedAt   string            `json:"created_at"`
	ActivatedAt *string           `json:"activated_at"`
}

func createRiskPolicy(t *testing.T, api *apiClient, token string, body map[string]any) apiResponse {
	t.Helper()
	return api.doWithToken(http.MethodPost, "/v1/risk/policies", body, token)
}

func decodeRiskPolicy(t *testing.T, resp apiResponse) riskPolicyTestDTO {
	t.Helper()
	var out riskPolicyTestDTO
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("decode risk policy: %v body=%s", err, resp.Body)
	}
	return out
}

func TestRiskPoliciesLifecycle(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	issuer, jwksURL := newJWKSServer(t)
	providerID := "alpha-pay"
	api := startAPIRaw(t, tenantID,
		"NEXO_AUTH_ISSUER=nexo-test",
		"NEXO_AUTH_AUDIENCE=nexo-api",
		"NEXO_AUTH_JWKS_URL="+jwksURL,
		"NEXO_AUTH_DEV_MODE=false",
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	merchantID := seedTenant(t, tenantID)
	adminToken := signTestToken(t, issuer, identityjwt.SignClaims{Subject: "admin-1", TenantID: tenantID, Roles: []string{"admin"}})
	operatorToken := signTestToken(t, issuer, identityjwt.SignClaims{Subject: "operator-1", TenantID: tenantID, Roles: []string{"operator"}})
	viewerToken := signTestToken(t, issuer, identityjwt.SignClaims{Subject: "viewer-1", TenantID: tenantID, Roles: []string{"viewer"}})
	api.token = adminToken

	// Creating a draft with invalid rules fails validation.
	invalidResp := createRiskPolicy(t, api, adminToken, map[string]any{
		"rules": []map[string]any{{"id": "bad-window", "type": "MAX_COUNT_WINDOW", "threshold": 3}},
	})
	if invalidResp.Status != http.StatusBadRequest {
		t.Fatalf("invalid rule status = %d, want 400 body=%s", invalidResp.Status, invalidResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies", invalidResp)
	if got := scalarInt(t, `SELECT count(*) FROM risk_policies WHERE tenant_id = $1`, tenantID); got != 0 {
		t.Fatalf("risk policies after invalid rule = %d, want 0", got)
	}

	// A viewer can list policies but cannot create or activate them.
	listResp := api.doWithToken(http.MethodGet, "/v1/risk/policies", nil, viewerToken)
	if listResp.Status != http.StatusOK {
		t.Fatalf("viewer list status = %d, want 200 body=%s", listResp.Status, listResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/risk/policies", listResp)
	viewerCreate := createRiskPolicy(t, api, viewerToken, map[string]any{
		"rules": []map[string]any{{"id": "max-tx", "type": "MAX_AMOUNT", "threshold": 50000}},
	})
	if viewerCreate.Status != http.StatusForbidden {
		t.Fatalf("viewer create status = %d, want 403 body=%s", viewerCreate.Status, viewerCreate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies", viewerCreate)

	// An operator creates draft v1 with a per-transaction limit.
	draftResp := createRiskPolicy(t, api, operatorToken, map[string]any{
		"rules": []map[string]any{{"id": "max-tx", "type": "MAX_AMOUNT", "threshold": 50000}},
	})
	if draftResp.Status != http.StatusCreated {
		t.Fatalf("create draft status = %d, want 201 body=%s", draftResp.Status, draftResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies", draftResp)
	v1 := decodeRiskPolicy(t, draftResp)
	if v1.Version != 1 || v1.Status != "DRAFT" || len(v1.Rules) != 1 || v1.Rules[0].ID != "max-tx" || v1.ActivatedAt != nil {
		t.Fatalf("draft v1 = %+v", v1)
	}

	// Draft v2 copies the rules of v1.
	copyResp := createRiskPolicy(t, api, adminToken, map[string]any{"copy_from": v1.ID})
	if copyResp.Status != http.StatusCreated {
		t.Fatalf("copy draft status = %d, want 201 body=%s", copyResp.Status, copyResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies", copyResp)
	v2 := decodeRiskPolicy(t, copyResp)
	if v2.Version != 2 || v2.Status != "DRAFT" || len(v2.Rules) != 1 || v2.Rules[0] != v1.Rules[0] {
		t.Fatalf("draft v2 = %+v, want copied rules %+v", v2, v1.Rules)
	}
	// Copying from an unknown version is a 404.
	missingCopy := createRiskPolicy(t, api, adminToken, map[string]any{"copy_from": "riskpol_missing"})
	if missingCopy.Status != http.StatusNotFound {
		t.Fatalf("copy missing status = %d, want 404 body=%s", missingCopy.Status, missingCopy.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies", missingCopy)

	// A viewer cannot activate a draft.
	viewerActivate := api.doWithToken(http.MethodPost, "/v1/risk/policies/"+v2.ID+"/activate", nil, viewerToken)
	if viewerActivate.Status != http.StatusForbidden {
		t.Fatalf("viewer activate status = %d, want 403 body=%s", viewerActivate.Status, viewerActivate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies/{id}/activate", viewerActivate)

	// An operator activates v2.
	activateResp := api.doWithToken(http.MethodPost, "/v1/risk/policies/"+v2.ID+"/activate", nil, operatorToken)
	if activateResp.Status != http.StatusOK {
		t.Fatalf("activate v2 status = %d, want 200 body=%s", activateResp.Status, activateResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies/{id}/activate", activateResp)
	activeV2 := decodeRiskPolicy(t, activateResp)
	if activeV2.ID != v2.ID || activeV2.Status != "ACTIVE" || activeV2.ActivatedAt == nil {
		t.Fatalf("activated v2 = %+v", activeV2)
	}
	if got := scalarString(t, `SELECT status FROM risk_policies WHERE tenant_id = $1 AND id = $2`, tenantID, v1.ID); got != "DRAFT" {
		t.Fatalf("v1 status after activating v2 = %s, want DRAFT", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND action = 'risk.policy.activated' AND actor = 'operator-1' AND resource_id = $2 AND metadata->>'version' = '2'`, tenantID, v2.ID); got != 1 {
		t.Fatalf("activation audit records = %d, want 1", got)
	}
	// Re-activating an ACTIVE policy is a conflict; unknown IDs are 404.
	again := api.doWithToken(http.MethodPost, "/v1/risk/policies/"+v2.ID+"/activate", nil, operatorToken)
	if again.Status != http.StatusConflict {
		t.Fatalf("re-activate status = %d, want 409 body=%s", again.Status, again.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies/{id}/activate", again)
	unknown := api.doWithToken(http.MethodPost, "/v1/risk/policies/riskpol_missing/activate", nil, operatorToken)
	if unknown.Status != http.StatusNotFound {
		t.Fatalf("activate unknown status = %d, want 404 body=%s", unknown.Status, unknown.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies/{id}/activate", unknown)

	// Evaluations now use v2 and record its version.
	denied := createPayment(t, api, merchantID, 60000, "EUR", "risk-policy-v2-denied")
	denyResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+denied.ID+"/authorize", nil, newKey("risk-policy-v2-deny"))
	if denyResp.Status != http.StatusUnprocessableEntity {
		t.Fatalf("v2 deny status = %d, want 422 body=%s", denyResp.Status, denyResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", denyResp)
	if got := scalarString(t, `SELECT policy_id || '|' || policy_version || '|' || decision FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantID, denied.ID); got != v2.ID+"|2|DENY" {
		t.Fatalf("v2 decision = %s, want %s|2|DENY", got, v2.ID)
	}

	// Draft v3 raises the limit; activating archives v2 and evaluations use v3.
	v3Resp := createRiskPolicy(t, api, adminToken, map[string]any{
		"rules": []map[string]any{{"id": "max-tx", "type": "MAX_AMOUNT", "threshold": 100000}},
	})
	if v3Resp.Status != http.StatusCreated {
		t.Fatalf("create v3 status = %d, want 201 body=%s", v3Resp.Status, v3Resp.Body)
	}
	v3 := decodeRiskPolicy(t, v3Resp)
	if v3.Version != 3 {
		t.Fatalf("v3 version = %d, want 3", v3.Version)
	}
	activateV3 := api.doWithToken(http.MethodPost, "/v1/risk/policies/"+v3.ID+"/activate", nil, operatorToken)
	if activateV3.Status != http.StatusOK {
		t.Fatalf("activate v3 status = %d, want 200 body=%s", activateV3.Status, activateV3.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/risk/policies/{id}/activate", activateV3)
	if got := scalarString(t, `SELECT status FROM risk_policies WHERE tenant_id = $1 AND id = $2`, tenantID, v2.ID); got != "ARCHIVED" {
		t.Fatalf("v2 status after activating v3 = %s, want ARCHIVED", got)
	}
	allowed := createPayment(t, api, merchantID, 60000, "EUR", "risk-policy-v3-allowed")
	allowResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+allowed.ID+"/authorize", nil, newKey("risk-policy-v3-allow"))
	if allowResp.Status != http.StatusOK {
		t.Fatalf("v3 allow status = %d, want 200 body=%s", allowResp.Status, allowResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", allowResp)
	if status := decodePayment(t, allowResp).Status; status != "AUTHORIZED" {
		t.Fatalf("v3 allowed payment status = %s, want AUTHORIZED", status)
	}
	if got := scalarString(t, `SELECT policy_id || '|' || policy_version || '|' || decision FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantID, allowed.ID); got != v3.ID+"|3|ALLOW" {
		t.Fatalf("v3 decision = %s, want %s|3|ALLOW", got, v3.ID)
	}
	// The earlier decision keeps the version that produced it.
	if got := scalarString(t, `SELECT policy_id || '|' || policy_version || '|' || decision FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantID, denied.ID); got != v2.ID+"|2|DENY" {
		t.Fatalf("historical decision = %s, want %s|2|DENY", got, v2.ID)
	}

	// Status filters and ordering are deterministic.
	drafts := api.doWithToken(http.MethodGet, "/v1/risk/policies?status=DRAFT", nil, adminToken)
	if drafts.Status != http.StatusOK {
		t.Fatalf("list drafts status = %d, want 200 body=%s", drafts.Status, drafts.Body)
	}
	var draftList struct {
		Data []riskPolicyTestDTO `json:"data"`
	}
	if err := json.Unmarshal(drafts.Body, &draftList); err != nil {
		t.Fatalf("decode draft list: %v body=%s", err, drafts.Body)
	}
	if len(draftList.Data) != 1 || draftList.Data[0].ID != v1.ID {
		t.Fatalf("draft list = %+v, want only v1", draftList.Data)
	}
	all := api.doWithToken(http.MethodGet, "/v1/risk/policies", nil, adminToken)
	if all.Status != http.StatusOK {
		t.Fatalf("list all status = %d, want 200 body=%s", all.Status, all.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/risk/policies", all)
	var allList struct {
		Data []riskPolicyTestDTO `json:"data"`
	}
	if err := json.Unmarshal(all.Body, &allList); err != nil {
		t.Fatalf("decode all list: %v body=%s", err, all.Body)
	}
	if len(allList.Data) != 3 || allList.Data[0].Version != 3 || allList.Data[1].Version != 2 || allList.Data[2].Version != 1 {
		t.Fatalf("all policies order = %+v, want versions 3,2,1", allList.Data)
	}
	badFilter := api.doWithToken(http.MethodGet, "/v1/risk/policies?status=NOPE", nil, adminToken)
	if badFilter.Status != http.StatusBadRequest {
		t.Fatalf("bad status filter = %d, want 400 body=%s", badFilter.Status, badFilter.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/risk/policies", badFilter)
}
