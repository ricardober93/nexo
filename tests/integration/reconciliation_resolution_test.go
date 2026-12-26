package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	paymentapplication "github.com/ricardober93/nexo/internal/payments/application"
)

func mintRoleToken(t *testing.T, api *apiClient, tenantID, subject string, roles []string) string {
	t.Helper()
	resp := api.doNoAuth(http.MethodPost, "/_dev/tokens", map[string]any{
		"tenant_id": tenantID,
		"subject":   subject,
		"roles":     roles,
	})
	if resp.Status != http.StatusOK {
		t.Fatalf("mint dev token status = %d, body=%s", resp.Status, resp.Body)
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil || payload.Token == "" {
		t.Fatalf("decode dev token: %v body=%s", err, resp.Body)
	}
	return payload.Token
}

func listDiscrepanciesForRun(t *testing.T, api *apiClient, runID string) []reconciliationDiscrepancyDTO {
	t.Helper()
	resp := api.do(http.MethodGet, "/v1/reconciliation/discrepancies?run_id="+runID, nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("list discrepancies status = %d body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/reconciliation/discrepancies", resp)
	var page reconciliationDiscrepanciesPageDTO
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		t.Fatalf("decode discrepancies: %v", err)
	}
	return page.Data
}

func TestReconciliationAutoResolvesUnknownAuthorization(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	from := time.Now().UTC()
	to := from.Add(time.Hour)

	sim.setFault(t, providerID, map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	payment := createPayment(t, api, merchantID, 60000, "EUR", "order-recon-auto-auth")
	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("recon-auto-auth"))
	if authResp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", authResp.Status, authResp.Body)
	}
	if got := decodePayment(t, authResp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after dropped response = %+v, want UNKNOWN", got)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)
	startResp := startReconciliationRun(t, api, providerID, from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d body=%s", startResp.Status, startResp.Body)
	}
	run := decodeReconciliationRun(t, startResp)
	waitFor(t, 10*time.Second, "auto resolution run completed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "COMPLETED"
	})

	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	resolved := decodePayment(t, getPaymentResp)
	if resolved.Status != "AUTHORIZED" {
		t.Fatalf("payment after auto resolution = %+v, want AUTHORIZED", resolved)
	}
	if got := scalarString(t, `SELECT status FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 ORDER BY created_at DESC LIMIT 1`, tenantID, payment.ID); got != "SUCCEEDED" {
		t.Fatalf("attempt status = %s, want SUCCEEDED", got)
	}
	discrepancies := listDiscrepanciesForRun(t, api, run.ID)
	if len(discrepancies) != 1 || discrepancies[0].Status != "RESOLVED_AUTO" || discrepancies[0].ResolvedBy != "reconciliation" || discrepancies[0].Resolution == "" {
		t.Fatalf("discrepancies = %+v, want one RESOLVED_AUTO", discrepancies)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'AUTHORIZE' AND payment_id = $2`, providerID, payment.ID); got != 1 {
		t.Fatalf("provider authorize operations = %d, want 1", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestReconciliationAutoResolvesUnknownCaptureWithSingleLedgerEntry(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	from := time.Now().UTC()
	to := from.Add(time.Hour)

	created := createPayment(t, api, merchantID, 80000, "EUR", "order-recon-auto-capture")
	authorizePayment(t, api, created.ID)
	sim.setFault(t, providerID, map[string]any{
		"operation": "CAPTURE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	captureResp := api.do(http.MethodPost, "/v1/payments/"+created.ID+"/capture", nil)
	if captureResp.Status != http.StatusAccepted {
		t.Fatalf("capture status = %d, want 202 body=%s", captureResp.Status, captureResp.Body)
	}
	if got := decodePayment(t, captureResp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after dropped capture = %+v, want UNKNOWN", got)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)
	startResp := startReconciliationRun(t, api, providerID, from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d body=%s", startResp.Status, startResp.Body)
	}
	run := decodeReconciliationRun(t, startResp)
	waitFor(t, 10*time.Second, "auto capture resolution run completed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "COMPLETED"
	})

	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+created.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	resolved := decodePayment(t, getPaymentResp)
	if resolved.Status != "CAPTURED" || resolved.CapturedAmount.MinorUnits != 80000 {
		t.Fatalf("payment after auto capture resolution = %+v, want CAPTURED 80000", resolved)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'capture'`, tenantID, created.ID); got != 1 {
		t.Fatalf("capture ledger entries = %d, want 1", got)
	}
	discrepancies := listDiscrepanciesForRun(t, api, run.ID)
	if len(discrepancies) != 1 || discrepancies[0].Status != "RESOLVED_AUTO" {
		t.Fatalf("discrepancies = %+v, want one RESOLVED_AUTO", discrepancies)
	}

	// Replaying the same evidence does not duplicate state or the capture entry.
	svc := newPaymentServiceForTest(t)
	if err := svc.ResolveFromEvidence(context.Background(), paymentapplication.ResolvePaymentCommand{
		TenantID:          tenantID,
		PaymentID:         created.ID,
		ProviderReference: discrepancies[0].ExternalRef,
		Operation:         "CAPTURE",
		Outcome:           "CAPTURED",
	}); err != nil {
		t.Fatalf("replay ResolveFromEvidence() unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'capture'`, tenantID, created.ID); got != 1 {
		t.Fatalf("capture ledger entries after replay = %d, want 1", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestReconciliationAutoFailsUnknownWhenExternalAbsent(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSONWithTimeout(providerID, sim.baseURL, 200),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	merchantID := seedTenant(t, tenantID)
	from := time.Now().UTC()
	to := from.Add(time.Hour)

	sim.setFault(t, providerID, map[string]any{
		"operation":  "AUTHORIZE",
		"mode":       "LATENCY",
		"remaining":  1,
		"latency_ms": 1000,
	})
	payment := createPayment(t, api, merchantID, 45000, "EUR", "order-recon-auto-failed")
	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("recon-auto-failed"))
	if authResp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", authResp.Status, authResp.Body)
	}
	if got := decodePayment(t, authResp); got.Status != "UNKNOWN" {
		t.Fatalf("payment after timeout = %+v, want UNKNOWN", got)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)
	startResp := startReconciliationRun(t, api, providerID, from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d body=%s", startResp.Status, startResp.Body)
	}
	run := decodeReconciliationRun(t, startResp)
	waitFor(t, 10*time.Second, "auto failed resolution run completed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "COMPLETED"
	})
	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	resolved := decodePayment(t, getPaymentResp)
	if resolved.Status != "FAILED" {
		t.Fatalf("payment after absence evidence = %+v, want FAILED", resolved)
	}
	discrepancies := listDiscrepanciesForRun(t, api, run.ID)
	if len(discrepancies) != 1 || discrepancies[0].Type != "MISSING_EXTERNAL" || discrepancies[0].Status != "RESOLVED_AUTO" {
		t.Fatalf("discrepancies = %+v, want one resolved MISSING_EXTERNAL", discrepancies)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestReconciliationRunFailsWhenAutoResolutionFails(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	from := time.Now().UTC()
	to := from.Add(time.Hour)

	sim.setFault(t, providerID, map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	payment := createPayment(t, api, merchantID, 30000, "EUR", "order-recon-auto-failure")
	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+payment.ID+"/authorize", nil, newKey("recon-auto-failure"))
	if authResp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202 body=%s", authResp.Status, authResp.Body)
	}
	// Force the latest attempt operation to disagree with the provider
	// operation evidence so the evidence resolver rejects it.
	if err := execSQLErr(t, `UPDATE payments_attempts SET operation = 'CANCEL' WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); err != nil {
		t.Fatalf("corrupt attempt operation: %v", err)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)
	startResp := startReconciliationRun(t, api, providerID, from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d body=%s", startResp.Status, startResp.Body)
	}
	run := decodeReconciliationRun(t, startResp)
	waitFor(t, 10*time.Second, "auto resolution failure run failed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "FAILED"
	})
	getResp := api.do(http.MethodGet, "/v1/reconciliation/runs/"+run.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get failed run status = %d", getResp.Status)
	}
	failed := decodeReconciliationRun(t, getResp)
	if failed.Status != "FAILED" || failed.Error == "" {
		t.Fatalf("failed run = %+v, want FAILED with error", failed)
	}
	if got := scalarInt(t, `SELECT count(*) FROM reconciliation_discrepancies WHERE tenant_id = $1 AND run_id = $2`, tenantID, run.ID); got != 0 {
		t.Fatalf("discrepancies persisted after failed resolution = %d, want 0", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestReconciliationManualResolutionRBACAndAudit(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	_ = seedTenant(t, tenantID)
	from := time.Now().UTC()
	to := from.Add(time.Hour)

	postSimulatorOperation(t, sim, providerID, "authorize", newKey("recon-manual-external"), "pay_manual_external", 55000)
	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)
	startResp := startReconciliationRun(t, api, providerID, from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d body=%s", startResp.Status, startResp.Body)
	}
	run := decodeReconciliationRun(t, startResp)
	waitFor(t, 10*time.Second, "manual resolution run completed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "COMPLETED"
	})
	discrepancies := listDiscrepanciesForRun(t, api, run.ID)
	if len(discrepancies) != 1 || discrepancies[0].Status != "OPEN" {
		t.Fatalf("discrepancies = %+v, want one OPEN", discrepancies)
	}
	discrepancyID := discrepancies[0].ID

	viewerToken := mintRoleToken(t, api, tenantID, "viewer-1", []string{"viewer"})
	viewerResp := api.doRequest(http.MethodPost, "/v1/reconciliation/discrepancies/"+discrepancyID+"/resolve", map[string]any{
		"resolution": "WRITTEN_OFF",
		"reason":     "viewer should not resolve",
	}, viewerToken, nil)
	if viewerResp.Status != http.StatusForbidden {
		t.Fatalf("viewer resolve status = %d, want 403 body=%s", viewerResp.Status, viewerResp.Body)
	}
	if got := scalarString(t, `SELECT status FROM reconciliation_discrepancies WHERE tenant_id = $1 AND id = $2`, tenantID, discrepancyID); got != "OPEN" {
		t.Fatalf("discrepancy status after viewer attempt = %s, want OPEN", got)
	}

	operatorToken := mintRoleToken(t, api, tenantID, "operator-1", []string{"operator"})
	resolveResp := api.doRequest(http.MethodPost, "/v1/reconciliation/discrepancies/"+discrepancyID+"/resolve", map[string]any{
		"resolution": "WRITTEN_OFF",
		"reason":     "confirmed with provider statement",
	}, operatorToken, nil)
	if resolveResp.Status != http.StatusOK {
		t.Fatalf("operator resolve status = %d body=%s", resolveResp.Status, resolveResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/reconciliation/discrepancies/{id}/resolve", resolveResp)
	var resolved reconciliationDiscrepancyDTO
	if err := json.Unmarshal(resolveResp.Body, &resolved); err != nil {
		t.Fatalf("decode resolved discrepancy: %v", err)
	}
	if resolved.Status != "RESOLVED_MANUAL" || resolved.ResolvedBy != "operator-1" || resolved.Reason != "confirmed with provider statement" || resolved.Resolution != "WRITTEN_OFF" {
		t.Fatalf("resolved discrepancy = %+v", resolved)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND resource_id = $2 AND action = 'reconciliation.discrepancy.resolved' AND actor = 'operator-1' AND metadata->>'resolution' = 'WRITTEN_OFF' AND metadata->>'reason' = 'confirmed with provider statement'`, tenantID, discrepancyID); got != 1 {
		t.Fatalf("audit records with resolution metadata = %d, want 1", got)
	}
	// Resolving an already resolved discrepancy conflicts.
	againResp := api.doRequest(http.MethodPost, "/v1/reconciliation/discrepancies/"+discrepancyID+"/resolve", map[string]any{
		"resolution": "WRITTEN_OFF",
		"reason":     "duplicate",
	}, operatorToken, nil)
	if againResp.Status != http.StatusConflict {
		t.Fatalf("second resolve status = %d, want 409 body=%s", againResp.Status, againResp.Body)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}
