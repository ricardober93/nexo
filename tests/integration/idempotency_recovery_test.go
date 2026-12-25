package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/payments/application"
)

type stubOperationState struct {
	Status            string `json:"status"`
	ProviderReference string `json:"provider_reference"`
	FailureClass      string `json:"failure_class"`
}

type stubState struct {
	Processed      map[string]stubOperationState `json:"processed"`
	AuthorizeCalls []string                      `json:"authorize_calls"`
	StatusCalls    []string                      `json:"status_calls"`
}

func readStubState(t *testing.T, path string) stubState {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read stub state: %v", err)
	}
	var state stubState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("decode stub state: %v", err)
	}
	if state.Processed == nil {
		state.Processed = map[string]stubOperationState{}
	}
	return state
}

func waitFor(t *testing.T, timeout time.Duration, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func authorizeExpectingTransportError(t *testing.T, api *apiClient, paymentID, key string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, api.baseURL+"/v1/payments/"+paymentID+"/authorize", nil)
	if err != nil {
		t.Fatalf("new authorize request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+api.token)
	req.Header.Set("Idempotency-Key", key)
	resp, err := api.http.Do(req)
	if err == nil {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("expected the API process to crash, got status %d body=%s", resp.StatusCode, body)
	}
}

func TestRecoveryAfterCrashFollowingProviderResponse(t *testing.T) {
	tenantID := uniqueTenantID(t)
	stateFile := filepath.Join(t.TempDir(), "stub-state.json")
	api1 := startAPI(t, tenantID,
		"NEXO_STUB_STATE_FILE="+stateFile,
		"NEXO_STUB_CRASH_AFTER_AUTHORIZE=true",
		"NEXO_IDEMPOTENCY_LEASE_MS=100",
		"NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS=100",
	)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api1, merchantID, 100000, "EUR", "order-crash-after-provider")
	key := newKey("crash-auth")
	authPath := "/v1/payments/" + created.ID + "/authorize"

	authorizeExpectingTransportError(t, api1, created.ID, key)
	api1.stop()

	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID); got != "PROCESSING" {
		t.Fatalf("payment status after crash = %s, want PROCESSING", got)
	}
	attemptID := scalarString(t, `SELECT id FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, created.ID)
	if got := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND id = $2`, tenantID, attemptID); got != "PENDING" {
		t.Fatalf("attempt status after crash = %s, want PENDING", got)
	}
	if got := scalarString(t, `SELECT state FROM payments_provider_operations WHERE tenant_id = $1 AND attempt_id = $2`, tenantID, attemptID); got != "PENDING" {
		t.Fatalf("provider operation state after crash = %s, want PENDING", got)
	}
	if got := scalarString(t, `SELECT idempotency_key FROM payments_provider_operations WHERE tenant_id = $1 AND attempt_id = $2`, tenantID, attemptID); got != attemptID {
		t.Fatalf("provider idempotency key = %q, want attempt id %q", got, attemptID)
	}
	if got := scalarString(t, `SELECT state FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); got != "IN_PROGRESS" {
		t.Fatalf("idempotency state after crash = %s, want IN_PROGRESS", got)
	}
	stateAfterCrash := readStubState(t, stateFile)
	if len(stateAfterCrash.AuthorizeCalls) != 1 || stateAfterCrash.AuthorizeCalls[0] != attemptID {
		t.Fatalf("external authorizations after crash = %v, want [%s]", stateAfterCrash.AuthorizeCalls, attemptID)
	}
	if op, ok := stateAfterCrash.Processed[attemptID]; !ok || op.Status != "SUCCEEDED" {
		t.Fatalf("provider processed state = %+v, ok=%v", op, ok)
	}

	// The restarted API must not send a second charge while the key is pending
	// recovery: the retry with the same key receives 202 with the resource.
	api2 := startAPI(t, tenantID,
		"NEXO_STUB_STATE_FILE="+stateFile,
		"NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS=100",
		"NEXO_IDEMPOTENCY_LEASE_MS=60000",
	)
	pending := api2.doIdempotent(http.MethodPost, authPath, nil, key)
	if pending.Status != http.StatusAccepted {
		t.Fatalf("retry while pending status = %d, want 202; body=%s", pending.Status, pending.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", pending)
	pendingPayment := decodePayment(t, pending)
	if pendingPayment.ID != created.ID || (pendingPayment.Status != "PROCESSING" && pendingPayment.Status != "UNKNOWN") {
		t.Fatalf("pending retry payment = %+v", pendingPayment)
	}
	if state := readStubState(t, stateFile); len(state.AuthorizeCalls) != 1 {
		t.Fatalf("retry while pending sent another external authorization: %v", state.AuthorizeCalls)
	}

	time.Sleep(150 * time.Millisecond)
	worker := startWorker(t,
		"NEXO_STUB_STATE_FILE="+stateFile,
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	)
	waitFor(t, 10*time.Second, "recovered payment AUTHORIZED", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID)
		state := scalarString(t, `SELECT state FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
		return status == "AUTHORIZED" && state == "COMPLETED"
	})

	if got := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND id = $2`, tenantID, attemptID); got != "SUCCEEDED" {
		t.Fatalf("attempt status after recovery = %s, want SUCCEEDED", got)
	}
	if got := scalarString(t, `SELECT provider_reference FROM payments_attempts WHERE tenant_id = $1 AND id = $2`, tenantID, attemptID); got != "stub_"+attemptID {
		t.Fatalf("attempt provider reference = %q, want stub_%s", got, attemptID)
	}
	if got := scalarString(t, `SELECT state FROM payments_provider_operations WHERE tenant_id = $1 AND attempt_id = $2`, tenantID, attemptID); got != "SUCCEEDED" {
		t.Fatalf("provider operation state after recovery = %s, want SUCCEEDED", got)
	}
	if got := scalarString(t, `SELECT provider_reference FROM payments_provider_operations WHERE tenant_id = $1 AND attempt_id = $2`, tenantID, attemptID); got != "stub_"+attemptID {
		t.Fatalf("provider operation reference = %q, want stub_%s", got, attemptID)
	}
	if got := scalarInt(t, `SELECT response_status FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); got != http.StatusOK {
		t.Fatalf("stored response status = %d, want 200", got)
	}
	if got := scalarInt(t, `SELECT attempts FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); got < 1 {
		t.Fatalf("recovery attempts = %d, want >= 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2 AND owner_id = '' AND lease_expires_at IS NULL`, tenantID, key); got != 1 {
		t.Fatalf("completed idempotency key still owns a lease")
	}
	body := scalarString(t, `SELECT convert_from(response_body, 'UTF8') FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
	if !strings.Contains(body, `"status":"AUTHORIZED"`) {
		t.Fatalf("stored response body = %s, want AUTHORIZED snapshot", body)
	}

	recoveredState := readStubState(t, stateFile)
	if len(recoveredState.AuthorizeCalls) != 1 || recoveredState.AuthorizeCalls[0] != attemptID {
		t.Fatalf("external authorizations after recovery = %v, want [%s]", recoveredState.AuthorizeCalls, attemptID)
	}
	if !containsString(recoveredState.StatusCalls, attemptID) {
		t.Fatalf("status calls = %v, want key %s", recoveredState.StatusCalls, attemptID)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}

	replay := api2.doIdempotent(http.MethodPost, authPath, nil, key)
	if replay.Status != http.StatusOK {
		t.Fatalf("replay after recovery status = %d, want 200; body=%s", replay.Status, replay.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", replay)
	if payment := decodePayment(t, replay); payment.Status != "AUTHORIZED" {
		t.Fatalf("replay payment = %+v, want AUTHORIZED", payment)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, created.ID); got != 1 {
		t.Fatalf("attempts after replay = %d, want 1", got)
	}
	if state := readStubState(t, stateFile); len(state.AuthorizeCalls) != 1 {
		t.Fatalf("replay sent another external authorization: %v", state.AuthorizeCalls)
	}
}

func TestRecoveryRetriesOperationThatNeverReachedProvider(t *testing.T) {
	tenantID := uniqueTenantID(t)
	stateFile := filepath.Join(t.TempDir(), "stub-state.json")
	api := startAPI(t, tenantID,
		"NEXO_STUB_STATE_FILE="+stateFile,
		"NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS=100",
	)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-never-reached")
	key := newKey("never-auth")
	attemptID := "att_never_" + strings.TrimPrefix(tenantID, "ten_")

	payloadHash, err := application.CanonicalPayloadHash(map[string]any{"payment_id": created.ID})
	if err != nil {
		t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
	}
	execSQL(t, `UPDATE payments_payment_intents
		SET status = 'PROCESSING', pending_operation = 'AUTHORIZE', pending_attempt_id = $3,
		    version = version + 1, updated_at = now()
		WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID, attemptID)
	execSQL(t, `INSERT INTO payments_attempts (
			id, tenant_id, payment_id, provider_id, operation, status,
			provider_reference, failure_class, created_at, updated_at
		) VALUES ($3, $1, $2, 'stub', 'AUTHORIZE', 'PENDING', '', '', now(), now())`,
		tenantID, created.ID, attemptID)
	execSQL(t, `INSERT INTO payments_provider_operations (
			id, tenant_id, payment_id, attempt_id, provider_id, type, idempotency_key,
			request_hash, state, provider_reference, error_class, started_at, finished_at
		) VALUES ($5, $1, $2, $3, 'stub', 'AUTHORIZE', $3, $4, 'PENDING', '', '', now(), NULL)`,
		tenantID, created.ID, attemptID, payloadHash[:], "pop_"+attemptID)
	execSQL(t, `INSERT INTO payments_idempotency_keys (
			tenant_id, operation, idempotency_key, request_hash, state,
			response_status, response_content_type, response_body, resource_id,
			created_at, completed_at, expires_at, owner_id, lease_expires_at, attempts
		) VALUES ($1, 'payment.authorize', $2, $4, 'IN_PROGRESS',
			0, '', ''::bytea, $3, now(), NULL, now() + interval '1 hour',
			'api-crashed', now() - interval '1 second', 0)`,
		tenantID, key, created.ID, payloadHash[:])

	worker := startWorker(t,
		"NEXO_STUB_STATE_FILE="+stateFile,
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
		"NEXO_RECOVERY_LEASE_MS=5000",
		"NEXO_RECOVERY_RETRY_DELAY_MS=100",
	)
	waitFor(t, 10*time.Second, "retried payment AUTHORIZED", func() bool {
		status := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID)
		state := scalarString(t, `SELECT state FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key)
		return status == "AUTHORIZED" && state == "COMPLETED"
	})

	if got := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND id = $2`, tenantID, attemptID); got != "SUCCEEDED" {
		t.Fatalf("attempt status after retry recovery = %s, want SUCCEEDED", got)
	}
	if got := scalarString(t, `SELECT state FROM payments_provider_operations WHERE tenant_id = $1 AND attempt_id = $2`, tenantID, attemptID); got != "SUCCEEDED" {
		t.Fatalf("provider operation state after retry recovery = %s, want SUCCEEDED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2`, tenantID, created.ID); got != 1 {
		t.Fatalf("attempts after retry recovery = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT response_status FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); got != http.StatusOK {
		t.Fatalf("stored response status = %d, want 200", got)
	}

	state := readStubState(t, stateFile)
	if len(state.AuthorizeCalls) != 1 || state.AuthorizeCalls[0] != attemptID {
		t.Fatalf("external authorizations = %v, want [%s]", state.AuthorizeCalls, attemptID)
	}
	if !containsString(state.StatusCalls, attemptID) {
		t.Fatalf("status calls = %v, want key %s", state.StatusCalls, attemptID)
	}
	if op, ok := state.Processed[attemptID]; !ok || op.Status != "SUCCEEDED" {
		t.Fatalf("provider processed state = %+v, ok=%v", op, ok)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}

	replay := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, key)
	if replay.Status != http.StatusOK {
		t.Fatalf("replay after retry recovery status = %d, want 200; body=%s", replay.Status, replay.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", replay)
	if payment := decodePayment(t, replay); payment.Status != "AUTHORIZED" {
		t.Fatalf("replay payment = %+v, want AUTHORIZED", payment)
	}
	if final := readStubState(t, stateFile); len(final.AuthorizeCalls) != 1 {
		t.Fatalf("replay sent another external authorization: %v", final.AuthorizeCalls)
	}
}

func TestProviderCallRunsOutsideDatabaseTransaction(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID,
		"NEXO_STUB_AUTHORIZE_DELAY_MS=1500",
		"NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS=150",
	)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-slow-provider")
	authPath := "/v1/payments/" + created.ID + "/authorize"
	key := newKey("slow-auth")

	resultCh := make(chan concurrentResult, 1)
	go func() {
		results := doConcurrently(api, []requestSpec{{
			method:  http.MethodPost,
			path:    authPath,
			headers: map[string]string{"Idempotency-Key": key},
		}})
		resultCh <- results[0]
	}()

	waitFor(t, 5*time.Second, "payment PROCESSING while provider is delayed", func() bool {
		return scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID) == "PROCESSING"
	})
	if got := scalarString(t, `SELECT state FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize' AND idempotency_key = $2`, tenantID, key); got != "IN_PROGRESS" {
		t.Fatalf("idempotency state during provider delay = %s, want IN_PROGRESS", got)
	}
	openTx := scalarInt(t, `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database()
		  AND state IN ('idle in transaction', 'idle in transaction (aborted)')`)
	if openTx != 0 {
		t.Fatalf("open transactions while provider is delayed = %d, want 0", openTx)
	}

	var result concurrentResult
	select {
	case result = <-resultCh:
	case <-time.After(10 * time.Second):
		t.Fatal("delayed authorize request did not finish in time")
	}
	if result.err != nil {
		t.Fatalf("delayed authorize error: %v", result.err)
	}
	if result.resp.Status != http.StatusOK {
		t.Fatalf("delayed authorize status = %d, want 200; body=%s", result.resp.Status, result.resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", result.resp)
	if payment := decodePayment(t, result.resp); payment.Status != "AUTHORIZED" {
		t.Fatalf("delayed authorize payment = %+v, want AUTHORIZED", payment)
	}
}
