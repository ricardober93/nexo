package integration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	identityjwt "github.com/ricardober93/nexo/internal/identity/adapters/jwt"
)

type testAPIKeyDTO struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	MerchantID string     `json:"merchant_id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type createAPIKeyResponse struct {
	APIKey testAPIKeyDTO `json:"api_key"`
	Secret string        `json:"secret"`
}

type apiKeysListResponse struct {
	Data []testAPIKeyDTO `json:"data"`
}

func newJWKSServer(t *testing.T) (*identityjwt.DevIssuer, string) {
	t.Helper()
	issuer, err := identityjwt.NewDevIssuer("nexo-test", "nexo-api")
	if err != nil {
		t.Fatalf("NewDevIssuer() unexpected error = %v", err)
	}
	server := httptest.NewServer(issuer.JWKSHandler())
	t.Cleanup(server.Close)
	return issuer, server.URL
}

func startAuthAPI(t *testing.T, tenantID, jwksURL string) *apiClient {
	t.Helper()
	return startAPIRaw(t, tenantID,
		"NEXO_AUTH_ISSUER=nexo-test",
		"NEXO_AUTH_AUDIENCE=nexo-api",
		"NEXO_AUTH_JWKS_URL="+jwksURL,
		"NEXO_AUTH_DEV_MODE=false",
	)
}

func signTestToken(t *testing.T, issuer *identityjwt.DevIssuer, claims identityjwt.SignClaims) string {
	t.Helper()
	token, err := issuer.Sign(claims)
	if err != nil {
		t.Fatalf("Sign() unexpected error = %v", err)
	}
	return token
}

func (c *apiClient) doWithTokenAndKey(method, path string, body any, token, idempotencyKey string) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, token, map[string]string{"Idempotency-Key": idempotencyKey})
}

func (c *apiClient) doWithAPIKey(method, path string, body any, apiKey string) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, "", map[string]string{"X-API-Key": apiKey})
}

func (c *apiClient) doWithAPIKeyIdempotent(method, path string, body any, apiKey, idempotencyKey string) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, "", map[string]string{
		"X-API-Key":       apiKey,
		"Idempotency-Key": idempotencyKey,
	})
}

func createTestAPIKey(t *testing.T, api *apiClient, token, merchantID string, scopes []string) createAPIKeyResponse {
	t.Helper()
	resp := api.doWithToken(http.MethodPost, "/v1/api-keys", map[string]any{
		"merchant_id": merchantID,
		"name":        "integration-key",
		"scopes":      scopes,
	}, token)
	if resp.Status != http.StatusCreated {
		t.Fatalf("create api key status = %d body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/api-keys", resp)
	var out createAPIKeyResponse
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("decode api key response: %v body=%s", err, resp.Body)
	}
	return out
}

func TestJWTAuthentication(t *testing.T) {
	tenantID := uniqueTenantID(t)
	issuer, jwksURL := newJWKSServer(t)
	api := startAuthAPI(t, tenantID, jwksURL)
	merchantID := seedTenant(t, tenantID)

	validToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "admin-1",
		TenantID: tenantID,
		Roles:    []string{"admin"},
	})
	body := map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-jwt",
	}
	created := api.doWithTokenAndKey(http.MethodPost, "/v1/payments", body, validToken, newKey("jwt-valid"))
	if created.Status != http.StatusCreated {
		t.Fatalf("valid token create status = %d body=%s", created.Status, created.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", created)

	expiredToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:   "admin-1",
		TenantID:  tenantID,
		Roles:     []string{"admin"},
		ExpiresAt: time.Now().Add(-time.Minute),
	})
	expired := api.doWithTokenAndKey(http.MethodPost, "/v1/payments", body, expiredToken, newKey("jwt-expired"))
	if expired.Status != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401; body=%s", expired.Status, expired.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", expired)

	parts := strings.Split(validToken, ".")
	if len(parts) != 3 {
		t.Fatalf("token parts = %d", len(parts))
	}
	replacement := "A"
	if strings.HasPrefix(parts[2], "A") {
		replacement = "B"
	}
	tamperedToken := parts[0] + "." + parts[1] + "." + replacement + parts[2][1:]
	tampered := api.doWithTokenAndKey(http.MethodPost, "/v1/payments", body, tamperedToken, newKey("jwt-tampered"))
	if tampered.Status != http.StatusUnauthorized {
		t.Fatalf("tampered token status = %d, want 401; body=%s", tampered.Status, tampered.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", tampered)

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","kid":"dev-key-1","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{
		"iss":       "nexo-test",
		"aud":       "nexo-api",
		"sub":       "admin-1",
		"tenant_id": tenantID,
		"roles":     []string{"admin"},
		"exp":       time.Now().Add(time.Hour).Unix(),
	})
	hsToken := header + "." + base64.RawURLEncoding.EncodeToString(claims) + ".AAAA"
	badAlg := api.doWithTokenAndKey(http.MethodPost, "/v1/payments", body, hsToken, newKey("jwt-alg"))
	if badAlg.Status != http.StatusUnauthorized {
		t.Fatalf("disallowed algorithm status = %d, want 401; body=%s", badAlg.Status, badAlg.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", badAlg)

}

func TestAPIKeyLifecycleAuditAndUse(t *testing.T) {
	tenantID := uniqueTenantID(t)
	issuer, jwksURL := newJWKSServer(t)
	api := startAuthAPI(t, tenantID, jwksURL)
	merchantID := seedTenant(t, tenantID)
	adminToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "admin-1",
		TenantID: tenantID,
		Roles:    []string{"admin"},
	})

	createdKey := createTestAPIKey(t, api, adminToken, merchantID, []string{"payments:read", "payments:write"})
	if !strings.HasPrefix(createdKey.Secret, "nexo_sk_") || !strings.HasPrefix(createdKey.Secret, createdKey.APIKey.Prefix) {
		t.Fatalf("secret = %q prefix = %q", createdKey.Secret, createdKey.APIKey.Prefix)
	}
	if createdKey.APIKey.ID == "" || createdKey.APIKey.TenantID != tenantID || createdKey.APIKey.MerchantID != merchantID {
		t.Fatalf("api key = %+v", createdKey.APIKey)
	}
	secretPart := strings.TrimPrefix(createdKey.Secret, createdKey.APIKey.Prefix)

	hashHex := scalarString(t, `SELECT encode(secret_hash, 'hex') FROM identity_api_keys WHERE tenant_id = $1 AND id = $2`, tenantID, createdKey.APIKey.ID)
	if len(hashHex) != 96 || strings.Contains(hashHex, secretPart) || strings.Contains(hashHex, createdKey.Secret) {
		t.Fatalf("stored secret_hash looks wrong (len=%d)", len(hashHex))
	}
	if got := scalarInt(t, `
		SELECT count(*) FROM identity_audit_records
		WHERE tenant_id = $1 AND action = 'api_key.created' AND resource_id = $2
		  AND actor = 'admin-1' AND metadata::text NOT LIKE '%' || $3 || '%'`, tenantID, createdKey.APIKey.ID, secretPart); got != 1 {
		t.Fatalf("audit records for api key creation = %d, want 1 without secret", got)
	}

	list := api.doWithToken(http.MethodGet, "/v1/api-keys", nil, adminToken)
	if list.Status != http.StatusOK {
		t.Fatalf("list api keys status = %d body=%s", list.Status, list.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/api-keys", list)
	if strings.Contains(string(list.Body), createdKey.Secret) || strings.Contains(string(list.Body), secretPart) {
		t.Fatalf("list response leaks secret: %s", list.Body)
	}
	var listed apiKeysListResponse
	if err := json.Unmarshal(list.Body, &listed); err != nil || len(listed.Data) != 1 || listed.Data[0].ID != createdKey.APIKey.ID {
		t.Fatalf("listed api keys = %+v, %v", listed, err)
	}

	// A valid API key resolves tenant, merchant and scopes without exposing it.
	paymentBody := map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-api-key",
	}
	keyCreate := api.doWithAPIKeyIdempotent(http.MethodPost, "/v1/payments", paymentBody, createdKey.Secret, newKey("apikey-create"))
	if keyCreate.Status != http.StatusCreated {
		t.Fatalf("api key create payment status = %d body=%s", keyCreate.Status, keyCreate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", keyCreate)
	paymentID := decodePayment(t, keyCreate).ID
	keyGet := api.doWithAPIKey(http.MethodGet, "/v1/payments/"+paymentID, nil, createdKey.Secret)
	if keyGet.Status != http.StatusOK {
		t.Fatalf("api key get payment status = %d body=%s", keyGet.Status, keyGet.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_api_keys WHERE tenant_id = $1 AND id = $2 AND last_used_at IS NOT NULL`, tenantID, createdKey.APIKey.ID); got != 1 {
		t.Fatalf("last_used_at not updated")
	}

	// Viewer cannot manage API keys.
	viewerToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "viewer-1",
		TenantID: tenantID,
		Roles:    []string{"viewer"},
	})
	viewerCreate := api.doWithToken(http.MethodPost, "/v1/api-keys", map[string]any{
		"merchant_id": merchantID, "name": "nope", "scopes": []string{"payments:read"},
	}, viewerToken)
	if viewerCreate.Status != http.StatusForbidden {
		t.Fatalf("viewer create api key status = %d, want 403; body=%s", viewerCreate.Status, viewerCreate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/api-keys", viewerCreate)

	revoke := api.doWithToken(http.MethodDelete, "/v1/api-keys/"+createdKey.APIKey.ID, nil, adminToken)
	if revoke.Status != http.StatusNoContent {
		t.Fatalf("revoke api key status = %d body=%s", revoke.Status, revoke.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_api_keys WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NOT NULL`, tenantID, createdKey.APIKey.ID); got != 1 {
		t.Fatalf("revoked_at not set")
	}
	if got := scalarInt(t, `
		SELECT count(*) FROM identity_audit_records
		WHERE tenant_id = $1 AND action = 'api_key.revoked' AND resource_id = $2
		  AND actor = 'admin-1' AND metadata::text NOT LIKE '%' || $3 || '%'`, tenantID, createdKey.APIKey.ID, secretPart); got != 1 {
		t.Fatalf("audit records for api key revoke = %d, want 1 without secret", got)
	}
	afterRevoke := api.doWithAPIKey(http.MethodGet, "/v1/payments/"+paymentID, nil, createdKey.Secret)
	if afterRevoke.Status != http.StatusUnauthorized {
		t.Fatalf("revoked api key status = %d, want 401; body=%s", afterRevoke.Status, afterRevoke.Body)
	}
	if strings.Contains(api.logs.String(), createdKey.Secret) || strings.Contains(api.logs.String(), secretPart) {
		t.Fatal("api logs leaked the api key secret")
	}
}

func TestRBACViewerAndAPIKeyScopes(t *testing.T) {
	tenantID := uniqueTenantID(t)
	issuer, jwksURL := newJWKSServer(t)
	api := startAuthAPI(t, tenantID, jwksURL)
	merchantID := seedTenant(t, tenantID)
	adminToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "admin-1",
		TenantID: tenantID,
		Roles:    []string{"admin"},
	})
	viewerToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "viewer-1",
		TenantID: tenantID,
		Roles:    []string{"viewer"},
	})
	operatorToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "operator-1",
		TenantID: tenantID,
		Roles:    []string{"operator"},
	})

	created := api.doWithTokenAndKey(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-rbac",
	}, adminToken, newKey("rbac-create"))
	if created.Status != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", created.Status, created.Body)
	}
	paymentID := decodePayment(t, created).ID
	authorized := api.doWithTokenAndKey(http.MethodPost, "/v1/payments/"+paymentID+"/authorize", nil, adminToken, newKey("rbac-auth"))
	if authorized.Status != http.StatusOK {
		t.Fatalf("authorize status = %d body=%s", authorized.Status, authorized.Body)
	}

	// Viewer can read but cannot capture.
	if resp := api.doWithToken(http.MethodGet, "/v1/payments/"+paymentID, nil, viewerToken); resp.Status != http.StatusOK {
		t.Fatalf("viewer read payment status = %d body=%s", resp.Status, resp.Body)
	}
	viewerCapture := api.doWithToken(http.MethodPost, "/v1/payments/"+paymentID+"/capture", nil, viewerToken)
	if viewerCapture.Status != http.StatusForbidden {
		t.Fatalf("viewer capture status = %d, want 403; body=%s", viewerCapture.Status, viewerCapture.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", viewerCapture)
	if current := decodePayment(t, api.doWithToken(http.MethodGet, "/v1/payments/"+paymentID, nil, adminToken)); current.Status != "AUTHORIZED" {
		t.Fatalf("payment changed after forbidden capture: %+v", current)
	}

	// API key without write scope cannot capture (same write permission used by refunds).
	readOnlyKey := createTestAPIKey(t, api, adminToken, merchantID, []string{"payments:read"})
	keyCapture := api.doWithAPIKey(http.MethodPost, "/v1/payments/"+paymentID+"/capture", nil, readOnlyKey.Secret)
	if keyCapture.Status != http.StatusForbidden {
		t.Fatalf("read-only api key capture status = %d, want 403; body=%s", keyCapture.Status, keyCapture.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", keyCapture)

	// Operator can perform payment writes.
	operatorCapture := api.doWithToken(http.MethodPost, "/v1/payments/"+paymentID+"/capture", nil, operatorToken)
	if operatorCapture.Status != http.StatusOK {
		t.Fatalf("operator capture status = %d body=%s", operatorCapture.Status, operatorCapture.Body)
	}
	if payment := decodePayment(t, operatorCapture); payment.Status != "CAPTURED" {
		t.Fatalf("operator captured payment = %+v", payment)
	}
}

func TestAuditRecordsAreImmutable(t *testing.T) {
	tenantID := uniqueTenantID(t)
	issuer, jwksURL := newJWKSServer(t)
	api := startAuthAPI(t, tenantID, jwksURL)
	merchantID := seedTenant(t, tenantID)
	adminToken := signTestToken(t, issuer, identityjwt.SignClaims{
		Subject:  "admin-1",
		TenantID: tenantID,
		Roles:    []string{"admin"},
	})
	createTestAPIKey(t, api, adminToken, merchantID, []string{"payments:read"})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, `UPDATE identity_audit_records SET action = 'tampered' WHERE tenant_id = $1`, tenantID); err == nil {
		t.Fatal("UPDATE audit record succeeded, want immutable rejection")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM identity_audit_records WHERE tenant_id = $1`, tenantID); err == nil {
		t.Fatal("DELETE audit record succeeded, want immutable rejection")
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND action = 'api_key.created'`, tenantID); got != 1 {
		t.Fatalf("audit records after mutation attempts = %d, want 1", got)
	}
}
