package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTenantIsolationMatrix(t *testing.T) {
	tenantA := uniqueTenantID(t)
	apiA := startAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)
	paymentA := createPayment(t, apiA, merchantA, 100000, "EUR", "order-a-matrix")
	authorizePayment(t, apiA, paymentA.ID)

	tenantB := uniqueTenantID(t)
	apiB := startAPI(t, tenantB)
	merchantB := seedTenant(t, tenantB)
	paymentB := createPayment(t, apiB, merchantB, 200000, "EUR", "order-b-matrix")
	authorizePayment(t, apiB, paymentB.ID)

	keyB := createTestAPIKey(t, apiB, apiB.token, merchantB, []string{"payments:read"})

	// Tenant A cannot read or mutate tenant B resources; all return 404.
	readB := apiA.do(http.MethodGet, "/v1/payments/"+paymentB.ID, nil)
	if readB.Status != http.StatusNotFound {
		t.Fatalf("tenant A reading tenant B payment status = %d, want 404; body=%s", readB.Status, readB.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", readB)

	attemptsB := apiA.do(http.MethodGet, "/v1/payments/"+paymentB.ID+"/attempts", nil)
	if attemptsB.Status != http.StatusNotFound {
		t.Fatalf("tenant A listing tenant B attempts status = %d, want 404; body=%s", attemptsB.Status, attemptsB.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", attemptsB)

	authorizeB := apiA.doIdempotent(http.MethodPost, "/v1/payments/"+paymentB.ID+"/authorize", nil, newKey("cross-auth"))
	if authorizeB.Status != http.StatusNotFound {
		t.Fatalf("tenant A authorizing tenant B payment status = %d, want 404; body=%s", authorizeB.Status, authorizeB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authorizeB)

	captureB := apiA.do(http.MethodPost, "/v1/payments/"+paymentB.ID+"/capture", nil)
	if captureB.Status != http.StatusNotFound {
		t.Fatalf("tenant A capturing tenant B payment status = %d, want 404; body=%s", captureB.Status, captureB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureB)

	cancelB := apiA.do(http.MethodPost, "/v1/payments/"+paymentB.ID+"/cancel", nil)
	if cancelB.Status != http.StatusNotFound {
		t.Fatalf("tenant A canceling tenant B payment status = %d, want 404; body=%s", cancelB.Status, cancelB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelB)

	// Tenant B payment is untouched by tenant A attempts.
	stillB := apiB.do(http.MethodGet, "/v1/payments/"+paymentB.ID, nil)
	if stillB.Status != http.StatusOK {
		t.Fatalf("tenant B reading own payment status = %d, body=%s", stillB.Status, stillB.Body)
	}
	if got := decodePayment(t, stillB); got.Status != "AUTHORIZED" {
		t.Fatalf("tenant B payment status = %s, want AUTHORIZED", got.Status)
	}

	// API key listing is scoped and cross-tenant revocation returns 404.
	listA := apiA.do(http.MethodGet, "/v1/api-keys", nil)
	if listA.Status != http.StatusOK {
		t.Fatalf("tenant A listing api keys status = %d, body=%s", listA.Status, listA.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/api-keys", listA)
	var listed apiKeysListResponse
	if err := json.Unmarshal(listA.Body, &listed); err != nil {
		t.Fatalf("decode api keys: %v body=%s", err, listA.Body)
	}
	if len(listed.Data) != 0 {
		t.Fatalf("tenant A listed foreign api keys: %+v", listed.Data)
	}
	revokeB := apiA.do(http.MethodDelete, "/v1/api-keys/"+keyB.APIKey.ID, nil)
	if revokeB.Status != http.StatusNotFound {
		t.Fatalf("tenant A revoking tenant B api key status = %d, want 404; body=%s", revokeB.Status, revokeB.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_api_keys WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL`, tenantB, keyB.APIKey.ID); got != 1 {
		t.Fatalf("tenant B api key was revoked cross-tenant")
	}

	// Tenant A own payment is still reachable.
	readA := apiA.do(http.MethodGet, "/v1/payments/"+paymentA.ID, nil)
	if readA.Status != http.StatusOK {
		t.Fatalf("tenant A reading own payment status = %d, body=%s", readA.Status, readA.Body)
	}
}

func TestTenantIDInBodyOrQueryIsRejected(t *testing.T) {
	tenantA := uniqueTenantID(t)
	tenantB := uniqueTenantID(t)
	apiA := startAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)
	_ = seedTenant(t, tenantB)

	// Body tenant_id different from the principal is rejected.
	foreignCreate := apiA.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"tenant_id":   tenantB,
		"merchant_id": merchantA,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-foreign-body",
	}, newKey("foreign-body"))
	if foreignCreate.Status != http.StatusBadRequest {
		t.Fatalf("foreign tenant_id in body status = %d, want 400; body=%s", foreignCreate.Status, foreignCreate.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_payment_intents WHERE tenant_id IN ($1, $2)`, tenantA, tenantB); got != 0 {
		t.Fatalf("payments persisted after foreign tenant body = %d, want 0", got)
	}

	// Matching tenant_id in body is harmless and keeps the authenticated scope.
	matchingCreate := apiA.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"tenant_id":   tenantA,
		"merchant_id": merchantA,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-matching-body",
	}, newKey("matching-body"))
	if matchingCreate.Status != http.StatusCreated {
		t.Fatalf("matching tenant_id in body status = %d, body=%s", matchingCreate.Status, matchingCreate.Body)
	}
	payment := decodePayment(t, matchingCreate)
	if got := scalarInt(t, `SELECT count(*) FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantA, payment.ID); got != 1 {
		t.Fatalf("payment not persisted under authenticated tenant")
	}

	// Query tenant_id different from the principal is rejected.
	foreignQuery := apiA.do(http.MethodGet, "/v1/payments/"+payment.ID+"?tenant_id="+tenantB, nil)
	if foreignQuery.Status != http.StatusBadRequest {
		t.Fatalf("foreign tenant_id in query status = %d, want 400; body=%s", foreignQuery.Status, foreignQuery.Body)
	}
	foreignAttempts := apiA.do(http.MethodGet, "/v1/payments/"+payment.ID+"/attempts?tenant_id="+tenantB, nil)
	if foreignAttempts.Status != http.StatusBadRequest {
		t.Fatalf("foreign tenant_id in attempts query status = %d, want 400; body=%s", foreignAttempts.Status, foreignAttempts.Body)
	}
	matchingQuery := apiA.do(http.MethodGet, "/v1/payments/"+payment.ID+"?tenant_id="+tenantA, nil)
	if matchingQuery.Status != http.StatusOK {
		t.Fatalf("matching tenant_id in query status = %d, body=%s", matchingQuery.Status, matchingQuery.Body)
	}

	// API key creation rejects a foreign tenant_id as well.
	foreignKey := apiA.doWithToken(http.MethodPost, "/v1/api-keys", map[string]any{
		"tenant_id":   tenantB,
		"merchant_id": merchantA,
		"name":        "foreign",
		"scopes":      []string{"payments:read"},
	}, apiA.token)
	if foreignKey.Status != http.StatusBadRequest {
		t.Fatalf("foreign tenant_id creating api key status = %d, want 400; body=%s", foreignKey.Status, foreignKey.Body)
	}
	foreignKeyList := apiA.do(http.MethodGet, "/v1/api-keys?tenant_id="+tenantB, nil)
	if foreignKeyList.Status != http.StatusBadRequest {
		t.Fatalf("foreign tenant_id listing api keys status = %d, want 400; body=%s", foreignKeyList.Status, foreignKeyList.Body)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_api_keys WHERE tenant_id IN ($1, $2)`, tenantA, tenantB); got != 0 {
		t.Fatalf("api keys persisted after foreign tenant request = %d, want 0", got)
	}
}

func TestRLSRequiresTenantContext(t *testing.T) {
	tenantA := uniqueTenantID(t)
	apiA := startAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)
	paymentA := createPayment(t, apiA, merchantA, 100000, "EUR", "order-rls-a")
	authorizePayment(t, apiA, paymentA.ID)
	capturePayment(t, apiA, paymentA.ID)
	keyA := createTestAPIKey(t, apiA, apiA.token, merchantA, []string{"payments:read"})

	tenantB := uniqueTenantID(t)
	apiB := startAPI(t, tenantB)
	merchantB := seedTenant(t, tenantB)
	createPayment(t, apiB, merchantB, 200000, "EUR", "order-rls-b")

	ensureRLSProbeRole(t)

	tables := []string{
		"identity_merchants",
		"identity_api_keys",
		"identity_audit_records",
		"payments_payment_intents",
		"payments_attempts",
		"payments_status_history",
		"payments_idempotency_keys",
		"payments_provider_operations",
		"ledger_accounts",
		"ledger_journal_entries",
		"ledger_postings",
	}
	for _, table := range tables {
		if got := scalarInt(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, tenantA); got == 0 {
			t.Fatalf("expected tenant A rows in %s before RLS check", table)
		}
	}

	// A connection without app.tenant_id sees no tenant rows at all.
	for _, table := range tables {
		if got := probeCount(t, table, ""); got != 0 {
			t.Fatalf("probe without app.tenant_id sees %d rows in %s, want 0", got, table)
		}
	}

	// With tenant A context the probe sees exactly tenant A rows.
	for _, table := range tables {
		want := scalarInt(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, tenantA)
		if got := probeCount(t, table, tenantA); got != want {
			t.Fatalf("probe with tenant A sees %d rows in %s, want %d", got, table, want)
		}
	}
	if got := probeCountWhere(t, "payments_payment_intents", tenantA, "tenant_id = $1", tenantB); got != 0 {
		t.Fatalf("probe with tenant A sees %d tenant B payments", got)
	}

	// With tenant B context the probe sees tenant B rows and not tenant A.
	if got := probeCountWhere(t, "payments_payment_intents", tenantB, "tenant_id = $1", tenantA); got != 0 {
		t.Fatalf("probe with tenant B sees %d tenant A payments", got)
	}
	if got := probeCount(t, "payments_payment_intents", tenantB); got != 1 {
		t.Fatalf("probe with tenant B sees %d payments, want 1", got)
	}

	// An INSERT for another tenant is rejected by the RLS WITH CHECK clause.
	if err := probeExec(t, tenantA, `
		INSERT INTO payments_payment_intents (
			id, tenant_id, merchant_id, amount_minor, currency, status,
			captured_minor, refunded_minor, reference, version, created_at, updated_at
		) VALUES ('pay_rls_denied', $1, $2, 100, 'EUR', 'CREATED', 0, 0, '', 1, now(), now())`,
		tenantB, merchantB,
	); err == nil {
		t.Fatal("RLS allowed inserting a payment for a foreign tenant")
	} else if !strings.Contains(strings.ToLower(err.Error()), "row-level security") {
		t.Fatalf("foreign insert failed with unexpected error: %v", err)
	}

	// The pre-authentication API key resolver still works without tenant
	// context while the direct table remains protected.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE nexo_rls_probe`); err != nil {
		t.Fatalf("set local role: %v", err)
	}
	var resolved string
	if err := tx.QueryRow(ctx, `SELECT id FROM identity_resolve_api_key($1)`, keyA.APIKey.ID).Scan(&resolved); err != nil {
		t.Fatalf("resolve api key via security definer: %v", err)
	}
	if resolved != keyA.APIKey.ID {
		t.Fatalf("resolved api key id = %q, want %q", resolved, keyA.APIKey.ID)
	}
}

func TestCompositeUniqueConstraintsAllowSameBusinessIDAcrossTenants(t *testing.T) {
	tenantA := uniqueTenantID(t)
	tenantB := uniqueTenantID(t)
	_ = seedTenant(t, tenantA)
	_ = seedTenant(t, tenantB)
	suffix := strings.TrimPrefix(tenantA, "ten_")
	paymentID := "pay_shared_" + suffix
	attemptID := "att_shared_" + suffix
	merchantID := "mer_shared_" + suffix
	idemKey := "idem_shared_" + suffix

	execSQL(t, `INSERT INTO identity_merchants (id, tenant_id, name) VALUES ($1, $2, $1), ($1, $3, $1)`, merchantID, tenantA, tenantB)
	execSQL(t, `
		INSERT INTO payments_payment_intents (
			id, tenant_id, merchant_id, amount_minor, currency, status,
			captured_minor, refunded_minor, reference, version, created_at, updated_at
		) VALUES
			($1, $2, $4, 1000, 'EUR', 'CREATED', 0, 0, 'shared', 1, now(), now()),
			($1, $3, $4, 1000, 'EUR', 'CREATED', 0, 0, 'shared', 1, now(), now())`,
		paymentID, tenantA, tenantB, merchantID)
	execSQL(t, `
		INSERT INTO payments_attempts (
			id, tenant_id, payment_id, provider_id, operation, status,
			provider_reference, failure_class, created_at, updated_at
		) VALUES
			($1, $2, $3, 'stub', 'AUTHORIZE', 'SUCCEEDED', '', '', now(), now()),
			($1, $4, $3, 'stub', 'AUTHORIZE', 'SUCCEEDED', '', '', now(), now())`,
		attemptID, tenantA, paymentID, tenantB)
	execSQL(t, `
		INSERT INTO payments_idempotency_keys (
			tenant_id, operation, idempotency_key, request_hash, state,
			resource_id, created_at, expires_at
		) VALUES
			($1, 'payment.create', $3, decode(repeat('00', 32), 'hex'), 'IN_PROGRESS', $4, now(), now() + interval '1 hour'),
			($2, 'payment.create', $3, decode(repeat('00', 32), 'hex'), 'IN_PROGRESS', $4, now(), now() + interval '1 hour')`,
		tenantA, tenantB, idemKey, paymentID)

	if got := scalarInt(t, `SELECT count(*) FROM payments_payment_intents WHERE id = $1`, paymentID); got != 2 {
		t.Fatalf("shared payment id rows = %d, want 2", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE id = $1`, attemptID); got != 2 {
		t.Fatalf("shared attempt id rows = %d, want 2", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_idempotency_keys WHERE idempotency_key = $1`, idemKey); got != 2 {
		t.Fatalf("shared idempotency key rows = %d, want 2", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_merchants WHERE id = $1`, merchantID); got != 2 {
		t.Fatalf("shared merchant id rows = %d, want 2", got)
	}
}

func authorizePayment(t *testing.T, api *apiClient, paymentID string) {
	t.Helper()
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+paymentID+"/authorize", nil, newKey("authorize"))
	if resp.Status != http.StatusOK {
		t.Fatalf("authorize payment status = %d, body=%s", resp.Status, resp.Body)
	}
	if got := decodePayment(t, resp); got.Status != "AUTHORIZED" {
		t.Fatalf("authorized payment status = %s, want AUTHORIZED", got.Status)
	}
}

func ensureRLSProbeRole(t *testing.T) {
	t.Helper()
	execSQL(t, `DO $$
		BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'nexo_rls_probe') THEN
				CREATE ROLE nexo_rls_probe NOLOGIN;
			END IF;
		END $$;`)
	execSQL(t, `GRANT USAGE ON SCHEMA public TO nexo_rls_probe`)
	execSQL(t, `GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO nexo_rls_probe`)
	execSQL(t, `GRANT EXECUTE ON FUNCTION identity_resolve_api_key(text) TO nexo_rls_probe`)
}

func probeCount(t *testing.T, table, tenantID string) int {
	t.Helper()
	if tenantID == "" {
		return probeCountWhere(t, table, "", "true")
	}
	return probeCountWhere(t, table, tenantID, "true")
}

func probeCountWhere(t *testing.T, table, tenantID, where string, args ...any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE nexo_rls_probe`); err != nil {
		t.Fatalf("set local role: %v", err)
	}
	if tenantID != "" {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
			t.Fatalf("set tenant context: %v", err)
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+where, args...).Scan(&count); err != nil {
		t.Fatalf("probe query %s: %v", table, err)
	}
	return count
}

func probeExec(t *testing.T, tenantID, query string, args ...any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE nexo_rls_probe`); err != nil {
		t.Fatalf("set local role: %v", err)
	}
	if tenantID != "" {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
			t.Fatalf("set tenant context: %v", err)
		}
	}
	_, err = tx.Exec(ctx, query, args...)
	return err
}
