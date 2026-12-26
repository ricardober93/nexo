package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

type reconciliationRunDTO struct {
	ID               string     `json:"id"`
	ProviderID       string     `json:"provider_id"`
	PeriodStart      time.Time  `json:"period_start"`
	PeriodEnd        time.Time  `json:"period_end"`
	Status           string     `json:"status"`
	Checked          int        `json:"checked"`
	Matched          int        `json:"matched"`
	DiscrepancyCount int        `json:"discrepancy_count"`
	Error            string     `json:"error"`
	CreatedAt        time.Time  `json:"created_at"`
	StartedAt        *time.Time `json:"started_at"`
	FinishedAt       *time.Time `json:"finished_at"`
}

type reconciliationDiscrepancyDTO struct {
	ID          string `json:"id"`
	RunID       string `json:"run_id"`
	ProviderID  string `json:"provider_id"`
	PaymentID   string `json:"payment_id"`
	ExternalRef string `json:"external_ref"`
	InternalRef string `json:"internal_ref"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Resolution  string `json:"resolution"`
	ResolvedBy  string `json:"resolved_by"`
	Reason      string `json:"reason"`
}

type reconciliationDiscrepanciesPageDTO struct {
	Data       []reconciliationDiscrepancyDTO `json:"data"`
	NextCursor string                         `json:"next_cursor"`
}

func decodeReconciliationRun(t *testing.T, resp apiResponse) reconciliationRunDTO {
	t.Helper()
	var run reconciliationRunDTO
	if err := json.Unmarshal(resp.Body, &run); err != nil {
		t.Fatalf("decode reconciliation run: %v; body=%s", err, resp.Body)
	}
	return run
}

func startReconciliationRun(t *testing.T, api *apiClient, providerID string, from, to time.Time) apiResponse {
	t.Helper()
	return api.do(http.MethodPost, "/v1/reconciliation/runs", map[string]any{
		"provider_id":  providerID,
		"period_start": from.UTC().Format(time.RFC3339Nano),
		"period_end":   to.UTC().Format(time.RFC3339Nano),
	})
}

func postSimulatorOperation(t *testing.T, sim *simulatorClient, providerID, operation, idempotencyKey, paymentID string, minor int64) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"idempotency_key": idempotencyKey,
		"payment_id":      paymentID,
		"amount":          map[string]any{"minor_units": minor, "currency": "EUR"},
	})
	if err != nil {
		t.Fatalf("marshal simulator operation: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, sim.baseURL+"/_simulator/"+providerID+"/operations/"+operation, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new simulator operation request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post simulator operation: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("simulator operation status = %d, want 200", resp.StatusCode)
	}
}

func TestReconciliationRunClassifiesAndIsIdempotent(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	// The simulator statement is provider-wide in the test database, so start
	// the period after operations left by earlier tests.
	from := time.Now().UTC()
	to := from.Add(time.Hour)

	// One fully matched captured payment (authorize + capture).
	_ = capturedPayment(t, api, merchantID, 100000, "order-reconciliation-matched")

	// One internal UNKNOWN authorization whose external operation succeeded:
	// status mismatch.
	sim.setFault(t, providerID, map[string]any{
		"operation": "AUTHORIZE",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	unknown := createPayment(t, api, merchantID, 50000, "EUR", "order-reconciliation-status")
	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+unknown.ID+"/authorize", nil, newKey("recon-auth-drop"))
	if authResp.Status != http.StatusAccepted {
		t.Fatalf("dropped authorize status = %d, want 202 body=%s", authResp.Status, authResp.Body)
	}

	// One external-only operation: missing internal.
	postSimulatorOperation(t, sim, providerID, "authorize", newKey("recon-external-only"), "pay_external_only", 70000)

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)

	startResp := startReconciliationRun(t, api, providerID, from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d, want 202 body=%s", startResp.Status, startResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/reconciliation/runs", startResp)
	run := decodeReconciliationRun(t, startResp)
	if run.Status != "PENDING" {
		t.Fatalf("started run = %+v, want PENDING", run)
	}
	waitFor(t, 10*time.Second, "reconciliation run completed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "COMPLETED"
	})

	getResp := api.do(http.MethodGet, "/v1/reconciliation/runs/"+run.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get run status = %d body=%s", getResp.Status, getResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/reconciliation/runs/{id}", getResp)
	completed := decodeReconciliationRun(t, getResp)
	// 3 internal operations: authorize+capture (matched) and the UNKNOWN authorize.
	if completed.Status != "COMPLETED" || completed.Checked != 3 || completed.Matched != 2 || completed.DiscrepancyCount != 2 {
		t.Fatalf("completed run = %+v, want checked=3 matched=2 discrepancies=2", completed)
	}
	if completed.StartedAt == nil || completed.FinishedAt == nil {
		t.Fatalf("completed run timestamps = %+v", completed)
	}

	runsResp := api.do(http.MethodGet, "/v1/reconciliation/runs?provider_id="+providerID+"&status=COMPLETED&from="+from.Format(time.RFC3339Nano)+"&to="+to.Format(time.RFC3339Nano), nil)
	if runsResp.Status != http.StatusOK {
		t.Fatalf("list runs status = %d body=%s", runsResp.Status, runsResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/reconciliation/runs", runsResp)
	var runsPage struct {
		Data []reconciliationRunDTO `json:"data"`
	}
	if err := json.Unmarshal(runsResp.Body, &runsPage); err != nil {
		t.Fatalf("decode runs page: %v", err)
	}
	if len(runsPage.Data) != 1 || runsPage.Data[0].ID != run.ID {
		t.Fatalf("runs page = %+v, want run %s", runsPage.Data, run.ID)
	}
	filteredResp := api.do(http.MethodGet, "/v1/reconciliation/discrepancies?from="+from.Format(time.RFC3339Nano)+"&to="+to.Format(time.RFC3339Nano), nil)
	if filteredResp.Status != http.StatusOK {
		t.Fatalf("period-filtered discrepancies status = %d body=%s", filteredResp.Status, filteredResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/reconciliation/discrepancies", filteredResp)
	var filteredPage reconciliationDiscrepanciesPageDTO
	if err := json.Unmarshal(filteredResp.Body, &filteredPage); err != nil {
		t.Fatalf("decode period-filtered discrepancies: %v", err)
	}
	if len(filteredPage.Data) != 2 {
		t.Fatalf("period-filtered discrepancies = %d, want 2", len(filteredPage.Data))
	}

	listResp := api.do(http.MethodGet, "/v1/reconciliation/discrepancies?provider_id="+providerID+"&type=STATUS_MISMATCH", nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("list discrepancies status = %d body=%s", listResp.Status, listResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/reconciliation/discrepancies", listResp)
	var page reconciliationDiscrepanciesPageDTO
	if err := json.Unmarshal(listResp.Body, &page); err != nil {
		t.Fatalf("decode discrepancies: %v", err)
	}
	if len(page.Data) != 1 || page.Data[0].Type != "STATUS_MISMATCH" || page.Data[0].PaymentID != unknown.ID ||
		page.Data[0].ExternalRef == "" || page.Data[0].InternalRef == "" {
		t.Fatalf("status mismatch discrepancies = %+v", page.Data)
	}
	missingResp := api.do(http.MethodGet, "/v1/reconciliation/discrepancies?type=MISSING_INTERNAL", nil)
	if missingResp.Status != http.StatusOK {
		t.Fatalf("list missing internal status = %d", missingResp.Status)
	}
	var missingPage reconciliationDiscrepanciesPageDTO
	if err := json.Unmarshal(missingResp.Body, &missingPage); err != nil {
		t.Fatalf("decode missing discrepancies: %v", err)
	}
	if len(missingPage.Data) != 1 || missingPage.Data[0].ExternalRef == "" {
		t.Fatalf("missing internal discrepancies = %+v", missingPage.Data)
	}
	// Another tenant cannot see the run or its discrepancies.
	otherAPI := startAPI(t, uniqueTenantID(t))
	if resp := otherAPI.do(http.MethodGet, "/v1/reconciliation/runs/"+run.ID, nil); resp.Status != http.StatusNotFound {
		t.Fatalf("other tenant get run status = %d, want 404", resp.Status)
	}
	if resp := otherAPI.do(http.MethodGet, "/v1/reconciliation/discrepancies", nil); resp.Status != http.StatusOK {
		t.Fatalf("other tenant list discrepancies status = %d", resp.Status)
	} else {
		var otherPage reconciliationDiscrepanciesPageDTO
		if err := json.Unmarshal(resp.Body, &otherPage); err != nil {
			t.Fatalf("decode other tenant discrepancies: %v", err)
		}
		if len(otherPage.Data) != 0 {
			t.Fatalf("other tenant discrepancies = %+v, want none", otherPage.Data)
		}
	}

	// Repeating the run over the same period must not duplicate open
	// discrepancies.
	repeatResp := startReconciliationRun(t, api, providerID, from, to)
	if repeatResp.Status != http.StatusAccepted {
		t.Fatalf("repeat run status = %d body=%s", repeatResp.Status, repeatResp.Body)
	}
	repeat := decodeReconciliationRun(t, repeatResp)
	waitFor(t, 10*time.Second, "repeat reconciliation run completed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, repeat.ID) == "COMPLETED"
	})
	// The UNKNOWN authorization discrepancy is resolved automatically from
	// provider evidence; the external-only discrepancy stays open and the
	// repeat run does not duplicate it.
	if got := scalarInt(t, `SELECT count(*) FROM reconciliation_discrepancies WHERE tenant_id = $1 AND status = 'OPEN'`, tenantID); got != 1 {
		t.Fatalf("open discrepancies after repeat = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM reconciliation_discrepancies WHERE tenant_id = $1`, tenantID); got != 2 {
		t.Fatalf("total discrepancies after repeat = %d, want 2", got)
	}
	if got := scalarString(t, `SELECT status FROM reconciliation_discrepancies WHERE tenant_id = $1 AND type = 'STATUS_MISMATCH'`, tenantID); got != "RESOLVED_AUTO" {
		t.Fatalf("status mismatch discrepancy after run = %s, want RESOLVED_AUTO", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestReconciliationRunFailsWhenStatementFails(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=50",
		"NEXO_RECONCILIATION_BATCH_SIZE=10",
	)
	from := time.Now().UTC().Add(-time.Hour)
	to := time.Now().UTC().Add(time.Hour)
	startResp := startReconciliationRun(t, api, "missing-pay", from, to)
	if startResp.Status != http.StatusAccepted {
		t.Fatalf("start run status = %d body=%s", startResp.Status, startResp.Body)
	}
	run := decodeReconciliationRun(t, startResp)
	waitFor(t, 10*time.Second, "reconciliation run failed", func() bool {
		return scalarString(t, `SELECT status FROM reconciliation_runs WHERE tenant_id = $1 AND id = $2`, tenantID, run.ID) == "FAILED"
	})
	getResp := api.do(http.MethodGet, "/v1/reconciliation/runs/"+run.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get failed run status = %d", getResp.Status)
	}
	failed := decodeReconciliationRun(t, getResp)
	if failed.Status != "FAILED" || failed.Error == "" || failed.FinishedAt == nil {
		t.Fatalf("failed run = %+v, want FAILED with error and finished_at", failed)
	}
	// A failed run does not block starting a new attempt.
	retryResp := startReconciliationRun(t, api, providerID, from, to)
	if retryResp.Status != http.StatusAccepted {
		t.Fatalf("retry run status = %d body=%s", retryResp.Status, retryResp.Body)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}
