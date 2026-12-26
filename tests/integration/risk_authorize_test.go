package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	identityjwt "github.com/ricardober93/nexo/internal/identity/adapters/jwt"
)

type riskExplanationTestDTO struct {
	RuleID   string `json:"rule_id"`
	RuleType string `json:"rule_type"`
	Reason   string `json:"reason"`
}

type riskAssessmentTestDTO struct {
	Decision      string                   `json:"decision"`
	PolicyID      string                   `json:"policy_id"`
	PolicyVersion int                      `json:"policy_version"`
	Explanations  []riskExplanationTestDTO `json:"explanations"`
}

type paymentWithRiskDTO struct {
	paymentDTO
	Risk *riskAssessmentTestDTO `json:"risk"`
}

func setRiskRules(t *testing.T, tenantID string, rules any) {
	t.Helper()
	raw, err := json.Marshal(rules)
	if err != nil {
		t.Fatalf("marshal risk rules: %v", err)
	}
	execSQL(t, `
		INSERT INTO risk_policies (id, tenant_id, version, status, rules, created_at, activated_at)
		VALUES ($1, $2, 1, 'ACTIVE', $3::jsonb, now(), now())
		ON CONFLICT (tenant_id, version) DO UPDATE SET rules = EXCLUDED.rules, status = 'ACTIVE'`,
		"riskpol_test_"+tenantID, tenantID, string(raw))
}

func reviewRisk(t *testing.T, api *apiClient, token, paymentID, decision, reason string) apiResponse {
	t.Helper()
	return api.doWithToken(http.MethodPost, "/v1/payments/"+paymentID+"/risk-review", map[string]any{
		"decision": decision, "reason": reason,
	}, token)
}

func getPaymentWithRisk(t *testing.T, api *apiClient, paymentID string) paymentWithRiskDTO {
	t.Helper()
	resp := api.do(http.MethodGet, "/v1/payments/"+paymentID, nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", resp)
	var out paymentWithRiskDTO
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("decode payment with risk: %v body=%s", err, resp.Body)
	}
	return out
}

func TestRiskAuthorizeDenyAllowAndReview(t *testing.T) {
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

	setRiskRules(t, tenantID, []map[string]any{
		{"id": "max-tx", "type": "MAX_AMOUNT", "threshold": 50000},
	})

	// A payment above the per-transaction limit is denied before routing and
	// never reaches the provider.
	denied := createPayment(t, api, merchantID, 60000, "EUR", "order-risk-denied")
	denyKey := newKey("risk-deny")
	denyResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+denied.ID+"/authorize", nil, denyKey)
	if denyResp.Status != http.StatusUnprocessableEntity {
		t.Fatalf("risk denied status = %d, want 422 body=%s", denyResp.Status, denyResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", denyResp)
	problem := decodeProblem(t, denyResp)
	if problem.Code != "RISK_DENIED" || problem.Type != "https://nexo.dev/problems/risk-denied" {
		t.Fatalf("risk denied problem = %+v", problem)
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, denied.ID); got != "CREATED" {
		t.Fatalf("denied payment status = %s, want CREATED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, providerID, denied.ID); got != 0 {
		t.Fatalf("provider operations for denied payment = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2 AND decision = 'DENY' AND policy_version = 1`, tenantID, denied.ID); got != 1 {
		t.Fatalf("persisted DENY decisions = %d, want 1", got)
	}
	if explanation := scalarString(t, `SELECT explanations::text FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantID, denied.ID); !strings.Contains(explanation, "max-tx") || !strings.Contains(explanation, "exceeds max amount") {
		t.Fatalf("deny explanations = %s", explanation)
	}
	// The same idempotency key replays the stored denial without new decisions.
	denyReplay := api.doIdempotent(http.MethodPost, "/v1/payments/"+denied.ID+"/authorize", nil, denyKey)
	if denyReplay.Status != http.StatusUnprocessableEntity || string(denyReplay.Body) != string(denyResp.Body) {
		t.Fatalf("deny replay = %d %s, want identical 422", denyReplay.Status, denyReplay.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2`, tenantID, denied.ID); got != 1 {
		t.Fatalf("risk decisions after replay = %d, want 1", got)
	}
	detail := getPaymentWithRisk(t, api, denied.ID)
	if detail.Status != "CREATED" || detail.Risk == nil || detail.Risk.Decision != "DENY" ||
		detail.Risk.PolicyID == "" || detail.Risk.PolicyVersion != 1 || len(detail.Risk.Explanations) == 0 {
		t.Fatalf("denied payment detail = %+v risk=%+v", detail.paymentDTO, detail.Risk)
	}

	// A payment within the limit is allowed and reaches the provider.
	allowed := createPayment(t, api, merchantID, 40000, "EUR", "order-risk-allowed")
	allowResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+allowed.ID+"/authorize", nil, newKey("risk-allow"))
	if allowResp.Status != http.StatusOK {
		t.Fatalf("risk allowed status = %d, want 200 body=%s", allowResp.Status, allowResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", allowResp)
	authorized := decodePayment(t, allowResp)
	if authorized.Status != "AUTHORIZED" {
		t.Fatalf("allowed payment = %+v, want AUTHORIZED", authorized)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'AUTHORIZE' AND payment_id = $2`, providerID, allowed.ID); got != 1 {
		t.Fatalf("provider authorize operations for allowed payment = %d, want 1", got)
	}
	allowedDetail := getPaymentWithRisk(t, api, allowed.ID)
	if allowedDetail.Risk == nil || allowedDetail.Risk.Decision != "ALLOW" || allowedDetail.Risk.PolicyVersion != 1 {
		t.Fatalf("allowed payment risk = %+v", allowedDetail.Risk)
	}

	// A payment above the review threshold is held in CREATED with 202.
	setRiskRules(t, tenantID, []map[string]any{
		{"id": "max-tx", "type": "MAX_AMOUNT", "threshold": 100000},
		{"id": "review-high", "type": "REVIEW_ABOVE_AMOUNT", "threshold": 30000},
	})
	held := createPayment(t, api, merchantID, 40000, "EUR", "order-risk-review")
	heldResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+held.ID+"/authorize", nil, newKey("risk-review"))
	if heldResp.Status != http.StatusAccepted {
		t.Fatalf("risk review status = %d, want 202 body=%s", heldResp.Status, heldResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", heldResp)
	heldPayment := decodePayment(t, heldResp)
	if heldPayment.Status != "CREATED" {
		t.Fatalf("held payment status = %s, want CREATED", heldPayment.Status)
	}
	heldDetail := getPaymentWithRisk(t, api, held.ID)
	if heldDetail.Risk == nil || heldDetail.Risk.Decision != "REVIEW" || len(heldDetail.Risk.Explanations) == 0 {
		t.Fatalf("held payment risk = %+v", heldDetail.Risk)
	}
	if got := scalarString(t, `SELECT status FROM risk_reviews WHERE tenant_id = $1 AND payment_id = $2`, tenantID, held.ID); got != "OPEN" {
		t.Fatalf("risk review status = %s, want OPEN", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, providerID, held.ID); got != 0 {
		t.Fatalf("provider operations for held payment = %d, want 0", got)
	}

	// A viewer cannot resolve the review.
	viewerResp := reviewRisk(t, api, viewerToken, held.ID, "APPROVE", "viewer should not decide")
	if viewerResp.Status != http.StatusForbidden {
		t.Fatalf("viewer risk review status = %d, want 403 body=%s", viewerResp.Status, viewerResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/risk-review", viewerResp)
	if got := scalarString(t, `SELECT status FROM risk_reviews WHERE tenant_id = $1 AND payment_id = $2`, tenantID, held.ID); got != "OPEN" {
		t.Fatalf("review status after viewer attempt = %s, want OPEN", got)
	}

	// An operator approves; the resolution is audited and the next
	// authorization continues to the provider.
	approveResp := reviewRisk(t, api, operatorToken, held.ID, "APPROVE", "verified customer")
	if approveResp.Status != http.StatusOK {
		t.Fatalf("approve review status = %d, want 200 body=%s", approveResp.Status, approveResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/risk-review", approveResp)
	approvedPayment := decodePayment(t, approveResp)
	if approvedPayment.Status != "CREATED" {
		t.Fatalf("approved payment status = %s, want CREATED until reauthorized", approvedPayment.Status)
	}
	if got := scalarString(t, `SELECT status || '|' || actor || '|' || reason FROM risk_reviews WHERE tenant_id = $1 AND payment_id = $2`, tenantID, held.ID); got != "APPROVED|operator-1|verified customer" {
		t.Fatalf("approved review row = %s", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND action = 'risk.review.approved' AND actor = 'operator-1' AND resource_id = $2 AND metadata->>'reason' = 'verified customer'`, tenantID, held.ID); got != 1 {
		t.Fatalf("approval audit records = %d, want 1", got)
	}
	// Resolving an already resolved review is a conflict.
	againResp := reviewRisk(t, api, operatorToken, held.ID, "REJECT", "too late")
	if againResp.Status != http.StatusConflict {
		t.Fatalf("second review status = %d, want 409 body=%s", againResp.Status, againResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/risk-review", againResp)

	approvedAuth := api.doIdempotent(http.MethodPost, "/v1/payments/"+held.ID+"/authorize", nil, newKey("risk-review-approved"))
	if approvedAuth.Status != http.StatusOK {
		t.Fatalf("approved reauthorize status = %d, want 200 body=%s", approvedAuth.Status, approvedAuth.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", approvedAuth)
	if status := decodePayment(t, approvedAuth).Status; status != "AUTHORIZED" {
		t.Fatalf("approved payment status = %s, want AUTHORIZED", status)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'AUTHORIZE' AND payment_id = $2`, providerID, held.ID); got != 1 {
		t.Fatalf("provider authorize operations after approval = %d, want 1", got)
	}
	approvedDetail := getPaymentWithRisk(t, api, held.ID)
	if approvedDetail.Risk == nil || approvedDetail.Risk.Decision != "ALLOW" {
		t.Fatalf("approved payment latest risk = %+v", approvedDetail.Risk)
	}

	// A rejected review stays denied, never calls the provider and is audited.
	rejected := createPayment(t, api, merchantID, 40000, "EUR", "order-risk-reject")
	rejectedHeld := api.doIdempotent(http.MethodPost, "/v1/payments/"+rejected.ID+"/authorize", nil, newKey("risk-reject"))
	if rejectedHeld.Status != http.StatusAccepted {
		t.Fatalf("reject candidate status = %d, want 202 body=%s", rejectedHeld.Status, rejectedHeld.Body)
	}
	rejectResp := reviewRisk(t, api, operatorToken, rejected.ID, "REJECT", "suspicious pattern")
	if rejectResp.Status != http.StatusOK {
		t.Fatalf("reject review status = %d, want 200 body=%s", rejectResp.Status, rejectResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/risk-review", rejectResp)
	if got := scalarString(t, `SELECT status FROM risk_reviews WHERE tenant_id = $1 AND payment_id = $2`, tenantID, rejected.ID); got != "REJECTED" {
		t.Fatalf("rejected review status = %s, want REJECTED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND action = 'risk.review.rejected' AND actor = 'operator-1' AND resource_id = $2 AND metadata->>'reason' = 'suspicious pattern'`, tenantID, rejected.ID); got != 1 {
		t.Fatalf("rejection audit records = %d, want 1", got)
	}
	rejectedAuth := api.doIdempotent(http.MethodPost, "/v1/payments/"+rejected.ID+"/authorize", nil, newKey("risk-review-rejected"))
	if rejectedAuth.Status != http.StatusUnprocessableEntity {
		t.Fatalf("rejected reauthorize status = %d, want 422 body=%s", rejectedAuth.Status, rejectedAuth.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", rejectedAuth)
	rejectedProblem := decodeProblem(t, rejectedAuth)
	if rejectedProblem.Code != "RISK_DENIED" {
		t.Fatalf("rejected authorize problem = %+v", rejectedProblem)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND payment_id = $2`, providerID, rejected.ID); got != 0 {
		t.Fatalf("provider operations for rejected payment = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM risk_decisions WHERE tenant_id = $1 AND payment_id = $2 AND decision = 'DENY'`, tenantID, rejected.ID); got != 1 {
		t.Fatalf("persisted DENY decisions after rejection = %d, want 1", got)
	}

	// Invalid review payloads are rejected.
	invalid := reviewRisk(t, api, operatorToken, rejected.ID, "MAYBE", "not a decision")
	if invalid.Status != http.StatusBadRequest {
		t.Fatalf("invalid review status = %d, want 400 body=%s", invalid.Status, invalid.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/risk-review", invalid)
}
