package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

type refundDTO struct {
	ID                string    `json:"id"`
	PaymentID         string    `json:"payment_id"`
	ProviderID        string    `json:"provider_id"`
	Amount            moneyDTO  `json:"amount"`
	ReservedAmount    moneyDTO  `json:"reserved_amount"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference"`
	FailureClass      string    `json:"failure_class"`
	Reason            string    `json:"reason"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type refundsPageDTO struct {
	Data       []refundDTO `json:"data"`
	NextCursor string      `json:"next_cursor"`
}

func decodeRefund(t *testing.T, resp apiResponse) refundDTO {
	t.Helper()
	var refund refundDTO
	if err := json.Unmarshal(resp.Body, &refund); err != nil {
		t.Fatalf("decode refund: %v; body=%s", err, resp.Body)
	}
	return refund
}

func decodeRefundsPage(t *testing.T, resp apiResponse) refundsPageDTO {
	t.Helper()
	var page refundsPageDTO
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		t.Fatalf("decode refunds page: %v; body=%s", err, resp.Body)
	}
	return page
}

func refundBody(minor int64, currency, reason string) map[string]any {
	return map[string]any{
		"amount": map[string]any{"minor_units": minor, "currency": currency},
		"reason": reason,
	}
}

func startProviderAPI(t *testing.T, tenantID string) (*apiClient, *simulatorClient, string) {
	t.Helper()
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	return api, sim, providerID
}

func postRefund(t *testing.T, api *apiClient, paymentID, key string, minor int64, reason string) apiResponse {
	t.Helper()
	return api.doIdempotent(http.MethodPost, "/v1/payments/"+paymentID+"/refunds", refundBody(minor, "EUR", reason), key)
}

func ledgerEntriesForPayment(t *testing.T, api *apiClient, paymentID string) []ledgerEntryDTO {
	t.Helper()
	return listLedgerEntries(t, api, "?payment_id="+paymentID).Data
}

func refundLedgerEntries(entries []ledgerEntryDTO) []ledgerEntryDTO {
	out := make([]ledgerEntryDTO, 0)
	for _, entry := range entries {
		if entry.SourceType == "refund" {
			out = append(out, entry)
		}
	}
	return out
}

func assertBalancedEntry(t *testing.T, entry ledgerEntryDTO) {
	t.Helper()
	debits := sumPostings(t, entry, "DEBIT")
	credits := sumPostings(t, entry, "CREDIT")
	if debits == 0 || debits != credits {
		t.Fatalf("entry %s unbalanced: debits=%d credits=%d", entry.ID, debits, credits)
	}
}

func TestRefundConcurrentTwoRequests(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-concurrent-two")
	path := "/v1/payments/" + payment.ID + "/refunds"

	results := doConcurrently(api, []requestSpec{
		{method: http.MethodPost, path: path, body: refundBody(60000, "EUR", "concurrent"), headers: map[string]string{"Idempotency-Key": newKey("refund-a")}},
		{method: http.MethodPost, path: path, body: refundBody(60000, "EUR", "concurrent"), headers: map[string]string{"Idempotency-Key": newKey("refund-b")}},
	})

	created, conflict := 0, 0
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("concurrent refund request error: %v", result.err)
		}
		validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", result.resp)
		switch result.resp.Status {
		case http.StatusCreated:
			created++
			refund := decodeRefund(t, result.resp)
			if refund.Status != "SUCCEEDED" || refund.Amount.MinorUnits != 60000 || refund.ReservedAmount.MinorUnits != 0 {
				t.Fatalf("accepted refund = %+v", refund)
			}
		case http.StatusConflict:
			conflict++
			if problem := decodeProblem(t, result.resp); problem.Code != "STATE_CONFLICT" {
				t.Fatalf("conflict problem = %+v", problem)
			}
		default:
			t.Fatalf("unexpected concurrent refund status = %d body=%s", result.resp.Status, result.resp.Body)
		}
	}
	if created != 1 || conflict != 1 {
		t.Fatalf("concurrent refunds: created=%d conflict=%d, want 1 and 1", created, conflict)
	}

	getResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d body=%s", getResp.Status, getResp.Body)
	}
	got := decodePayment(t, getResp)
	if got.Status != "PARTIALLY_REFUNDED" || got.RefundedAmount.MinorUnits != 60000 {
		t.Fatalf("payment after concurrent refund = %+v", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_refunds WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refunds in db = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'REFUND' AND payment_id = $2`, providerID, payment.ID); got != 1 {
		t.Fatalf("provider refund operations = %d, want 1", got)
	}

	refundEntries := refundLedgerEntries(ledgerEntriesForPayment(t, api, payment.ID))
	if len(refundEntries) != 1 {
		t.Fatalf("refund ledger entries = %d, want 1", len(refundEntries))
	}
	entry := refundEntries[0]
	assertBalancedEntry(t, entry)
	// 60000 refund over 100000 captured with 3000 fee -> fee reversal 1800.
	clearingID := accountIDByType(t, tenantID, "PROVIDER_CLEARING", providerID, "EUR")
	merchantAccountID := accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")
	feeAccountID := accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")
	if p := postingByAccount(t, entry, clearingID); p.Direction != "CREDIT" || p.Amount.MinorUnits != 60000 {
		t.Fatalf("clearing posting = %+v, want CREDIT 60000", p)
	}
	if p := postingByAccount(t, entry, merchantAccountID); p.Direction != "DEBIT" || p.Amount.MinorUnits != 58200 {
		t.Fatalf("merchant posting = %+v, want DEBIT 58200", p)
	}
	if p := postingByAccount(t, entry, feeAccountID); p.Direction != "DEBIT" || p.Amount.MinorUnits != 1800 {
		t.Fatalf("fee posting = %+v, want DEBIT 1800", p)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events = %d, want 1", got)
	}
}

func TestRefundConcurrentTenRequests(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, _ := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-concurrent-ten")
	path := "/v1/payments/" + payment.ID + "/refunds"

	requests := make([]requestSpec, 0, 10)
	for i := 0; i < 10; i++ {
		requests = append(requests, requestSpec{
			method:  http.MethodPost,
			path:    path,
			body:    refundBody(20000, "EUR", "concurrent-ten"),
			headers: map[string]string{"Idempotency-Key": newKey("refund-ten")},
		})
	}
	results := doConcurrently(api, requests)
	created, conflict := 0, 0
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("concurrent refund request error: %v", result.err)
		}
		validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", result.resp)
		switch result.resp.Status {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected concurrent refund status = %d body=%s", result.resp.Status, result.resp.Body)
		}
	}
	if created != 5 || conflict != 5 {
		t.Fatalf("ten concurrent refunds: created=%d conflict=%d, want 5 and 5", created, conflict)
	}

	getResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getResp.Status)
	}
	got := decodePayment(t, getResp)
	if got.Status != "REFUNDED" || got.RefundedAmount.MinorUnits != 100000 {
		t.Fatalf("payment after ten concurrent refunds = %+v", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_refunds WHERE tenant_id = $1 AND payment_id = $2 AND status = 'SUCCEEDED'`, tenantID, payment.ID); got != 5 {
		t.Fatalf("succeeded refunds in db = %d, want 5", got)
	}
	entries := ledgerEntriesForPayment(t, api, payment.ID)
	refundEntries := refundLedgerEntries(entries)
	if len(refundEntries) != 5 {
		t.Fatalf("refund ledger entries = %d, want 5", len(refundEntries))
	}
	for _, entry := range refundEntries {
		assertBalancedEntry(t, entry)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refunded events = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 4 {
		t.Fatalf("partially_refunded events = %d, want 4", got)
	}
}

func TestRefundIdempotentReplayAndQueries(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-replay")
	key := newKey("refund-replay")

	first := postRefund(t, api, payment.ID, key, 25000, "customer request")
	if first.Status != http.StatusCreated {
		t.Fatalf("first refund status = %d body=%s", first.Status, first.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", first)
	refund := decodeRefund(t, first)
	if refund.Status != "SUCCEEDED" || refund.Amount.MinorUnits != 25000 || refund.ReservedAmount.MinorUnits != 0 || refund.Reason != "customer request" {
		t.Fatalf("first refund = %+v", refund)
	}
	if got := first.Header.Get("Location"); got != "/v1/refunds/"+refund.ID {
		t.Fatalf("Location = %q, want /v1/refunds/%s", got, refund.ID)
	}

	replay := postRefund(t, api, payment.ID, key, 25000, "customer request")
	if replay.Status != http.StatusCreated {
		t.Fatalf("replay refund status = %d body=%s", replay.Status, replay.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", replay)
	if got := decodeRefund(t, replay); got.ID != refund.ID {
		t.Fatalf("replay refund id = %s, want %s", got.ID, refund.ID)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_refunds WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refunds after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'REFUND' AND payment_id = $2`, providerID, payment.ID); got != 1 {
		t.Fatalf("provider refund operations after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund ledger entries after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund events after replay = %d, want 1", got)
	}

	conflict := postRefund(t, api, payment.ID, key, 26000, "customer request")
	if conflict.Status != http.StatusConflict {
		t.Fatalf("same key different payload status = %d, want 409 body=%s", conflict.Status, conflict.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", conflict)
	if problem := decodeProblem(t, conflict); problem.Code != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("conflict problem = %+v", problem)
	}

	getResp := api.do(http.MethodGet, "/v1/refunds/"+refund.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get refund status = %d body=%s", getResp.Status, getResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/refunds/{id}", getResp)
	if got := decodeRefund(t, getResp); got.ID != refund.ID || got.Status != "SUCCEEDED" {
		t.Fatalf("get refund = %+v", got)
	}
	listResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID+"/refunds", nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("list refunds status = %d body=%s", listResp.Status, listResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/refunds", listResp)
	page := decodeRefundsPage(t, listResp)
	if len(page.Data) != 1 || page.Data[0].ID != refund.ID {
		t.Fatalf("refunds page = %+v", page)
	}

	// Cross-tenant reads and writes return 404 without leaking existence.
	otherTenant := uniqueTenantID(t)
	otherAPI := startAPI(t, otherTenant)
	seedTenant(t, otherTenant)
	crossGet := otherAPI.do(http.MethodGet, "/v1/refunds/"+refund.ID, nil)
	if crossGet.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant get refund status = %d, want 404 body=%s", crossGet.Status, crossGet.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/refunds/{id}", crossGet)
	crossList := otherAPI.do(http.MethodGet, "/v1/payments/"+payment.ID+"/refunds", nil)
	if crossList.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant list refunds status = %d, want 404 body=%s", crossList.Status, crossList.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/refunds", crossList)
	crossCreate := postRefund(t, otherAPI, payment.ID, newKey("cross-refund"), 1000, "cross")
	if crossCreate.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant refund status = %d, want 404 body=%s", crossCreate.Status, crossCreate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", crossCreate)

	// The new tables keep RLS enforced: no tenant context sees no rows and a
	// foreign tenant insert is rejected.
	ensureRLSProbeRole(t)
	for _, table := range []string{"payments_refunds", "platform_outbox"} {
		want := scalarInt(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, tenantID)
		if want == 0 {
			t.Fatalf("expected tenant rows in %s", table)
		}
		if got := probeCount(t, table, ""); got != 0 {
			t.Fatalf("probe without tenant sees %d rows in %s, want 0", got, table)
		}
		if got := probeCount(t, table, tenantID); got != want {
			t.Fatalf("probe with tenant sees %d rows in %s, want %d", got, table, want)
		}
	}
	if err := probeExec(t, tenantID, `
		INSERT INTO payments_refunds (
			id, tenant_id, payment_id, provider_id, amount_minor, currency,
			status, reason, created_at, updated_at
		) VALUES ('ref_rls_denied', $1, $2, 'stub', 100, 'EUR', 'PROCESSING', '', now(), now())`,
		otherTenant, payment.ID); err == nil {
		t.Fatal("RLS allowed inserting a refund for a foreign tenant")
	} else if !strings.Contains(strings.ToLower(err.Error()), "row-level security") {
		t.Fatalf("foreign refund insert error = %v, want row-level security", err)
	}
}

func TestRefundUnknownKeepsReservation(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-unknown")

	sim.setFault(t, providerID, map[string]any{
		"operation": "REFUND",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})

	unknownResp := postRefund(t, api, payment.ID, newKey("refund-unknown"), 40000, "lost response")
	if unknownResp.Status != http.StatusAccepted {
		t.Fatalf("unknown refund status = %d, want 202 body=%s", unknownResp.Status, unknownResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", unknownResp)
	unknown := decodeRefund(t, unknownResp)
	if unknown.Status != "UNKNOWN" || unknown.Amount.MinorUnits != 40000 || unknown.ReservedAmount.MinorUnits != 40000 {
		t.Fatalf("unknown refund = %+v, want UNKNOWN with 40000 reserved", unknown)
	}
	if got := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != 40000 {
		t.Fatalf("reserved amount after UNKNOWN = %d, want 40000", got)
	}
	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	gotPayment := decodePayment(t, getPaymentResp)
	if gotPayment.Status != "CAPTURED" || gotPayment.RefundedAmount.MinorUnits != 0 {
		t.Fatalf("payment after UNKNOWN refund = %+v", gotPayment)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("refund ledger entries after UNKNOWN = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type LIKE 'payment.%refunded.v1'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("refund events after UNKNOWN = %d, want 0", got)
	}
	// The provider did process the refund even though the response was lost.
	if got := scalarString(t, `SELECT status FROM simulator.simulator_operations WHERE provider_id = $1 AND idempotency_key = $2`, providerID, unknown.ID); got != "SUCCEEDED" {
		t.Fatalf("provider refund status = %s, want SUCCEEDED", got)
	}

	// The 40000 reservation leaves only 60000 available.
	tooMuch := postRefund(t, api, payment.ID, newKey("refund-too-much"), 70000, "over available")
	if tooMuch.Status != http.StatusConflict {
		t.Fatalf("refund over available status = %d, want 409 body=%s", tooMuch.Status, tooMuch.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", tooMuch)

	remainingResp := postRefund(t, api, payment.ID, newKey("refund-remaining"), 60000, "remaining")
	if remainingResp.Status != http.StatusCreated {
		t.Fatalf("remaining refund status = %d body=%s", remainingResp.Status, remainingResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", remainingResp)
	if got := decodeRefund(t, remainingResp); got.Status != "SUCCEEDED" {
		t.Fatalf("remaining refund = %+v", got)
	}
	getPaymentResp = api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment after remaining status = %d", getPaymentResp.Status)
	}
	gotPayment = decodePayment(t, getPaymentResp)
	if gotPayment.Status != "PARTIALLY_REFUNDED" || gotPayment.RefundedAmount.MinorUnits != 60000 {
		t.Fatalf("payment after remaining refund = %+v", gotPayment)
	}
	if got := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != 40000 {
		t.Fatalf("reserved amount after remaining refund = %d, want 40000", got)
	}
	refundEntries := refundLedgerEntries(ledgerEntriesForPayment(t, api, payment.ID))
	if len(refundEntries) != 1 {
		t.Fatalf("refund ledger entries = %d, want 1", len(refundEntries))
	}
	assertBalancedEntry(t, refundEntries[0])

	listResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID+"/refunds", nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("list refunds status = %d", listResp.Status)
	}
	page := decodeRefundsPage(t, listResp)
	if len(page.Data) != 2 || page.Data[0].ID != unknown.ID || page.Data[1].Status != "SUCCEEDED" {
		t.Fatalf("refunds list = %+v", page)
	}
}

func TestRefundSequentialPartialTotalAndValidation(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-sequential")

	firstResp := postRefund(t, api, payment.ID, newKey("refund-first"), 25000, "partial")
	if firstResp.Status != http.StatusCreated {
		t.Fatalf("first refund status = %d body=%s", firstResp.Status, firstResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", firstResp)
	first := decodeRefund(t, firstResp)
	getResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	got := decodePayment(t, getResp)
	if got.Status != "PARTIALLY_REFUNDED" || got.RefundedAmount.MinorUnits != 25000 {
		t.Fatalf("payment after first refund = %+v", got)
	}

	secondResp := postRefund(t, api, payment.ID, newKey("refund-second"), 75000, "total")
	if secondResp.Status != http.StatusCreated {
		t.Fatalf("second refund status = %d body=%s", secondResp.Status, secondResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", secondResp)
	second := decodeRefund(t, secondResp)
	getResp = api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	got = decodePayment(t, getResp)
	if got.Status != "REFUNDED" || got.RefundedAmount.MinorUnits != 100000 {
		t.Fatalf("payment after total refund = %+v", got)
	}

	entries := refundLedgerEntries(ledgerEntriesForPayment(t, api, payment.ID))
	if len(entries) != 2 {
		t.Fatalf("refund ledger entries = %d, want 2", len(entries))
	}
	for _, entry := range entries {
		assertBalancedEntry(t, entry)
	}
	clearingID := accountIDByType(t, tenantID, "PROVIDER_CLEARING", providerID, "EUR")
	merchantAccountID := accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")
	feeAccountID := accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")
	// Partial 25000 -> merchant 24250, fee 750, clearing 25000.
	if p := postingByAccount(t, entries[0], merchantAccountID); p.Direction != "DEBIT" || p.Amount.MinorUnits != 24250 {
		t.Fatalf("first merchant posting = %+v, want DEBIT 24250", p)
	}
	if p := postingByAccount(t, entries[0], feeAccountID); p.Direction != "DEBIT" || p.Amount.MinorUnits != 750 {
		t.Fatalf("first fee posting = %+v, want DEBIT 750", p)
	}
	if p := postingByAccount(t, entries[0], clearingID); p.Direction != "CREDIT" || p.Amount.MinorUnits != 25000 {
		t.Fatalf("first clearing posting = %+v, want CREDIT 25000", p)
	}
	// Total 75000 -> merchant 72750, fee 2250, clearing 75000.
	if p := postingByAccount(t, entries[1], merchantAccountID); p.Direction != "DEBIT" || p.Amount.MinorUnits != 72750 {
		t.Fatalf("second merchant posting = %+v, want DEBIT 72750", p)
	}
	if p := postingByAccount(t, entries[1], feeAccountID); p.Direction != "DEBIT" || p.Amount.MinorUnits != 2250 {
		t.Fatalf("second fee posting = %+v, want DEBIT 2250", p)
	}
	if p := postingByAccount(t, entries[1], clearingID); p.Direction != "CREDIT" || p.Amount.MinorUnits != 75000 {
		t.Fatalf("second clearing posting = %+v, want CREDIT 75000", p)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refunded events = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events = %d, want 1", got)
	}

	// Validation and state conflicts.
	created := createPayment(t, api, merchantID, 50000, "EUR", "order-refund-not-captured")
	notCaptured := postRefund(t, api, created.ID, newKey("refund-not-captured"), 1000, "nope")
	if notCaptured.Status != http.StatusConflict {
		t.Fatalf("refund on CREATED status = %d, want 409 body=%s", notCaptured.Status, notCaptured.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", notCaptured)

	over := postRefund(t, api, payment.ID, newKey("refund-over"), 1, "over")
	if over.Status != http.StatusConflict {
		t.Fatalf("refund on fully refunded status = %d, want 409 body=%s", over.Status, over.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", over)

	missingKey := api.do(http.MethodPost, "/v1/payments/"+payment.ID+"/refunds", refundBody(100, "EUR", "missing key"))
	if missingKey.Status != http.StatusBadRequest {
		t.Fatalf("missing idempotency key status = %d, want 400 body=%s", missingKey.Status, missingKey.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", missingKey)

	badLimit := api.do(http.MethodGet, "/v1/payments/"+payment.ID+"/refunds?limit=0", nil)
	if badLimit.Status != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d, want 400", badLimit.Status)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/refunds", badLimit)

	firstPage := api.do(http.MethodGet, "/v1/payments/"+payment.ID+"/refunds?limit=1", nil)
	if firstPage.Status != http.StatusOK {
		t.Fatalf("first refund page status = %d body=%s", firstPage.Status, firstPage.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/refunds", firstPage)
	page := decodeRefundsPage(t, firstPage)
	if len(page.Data) != 1 || page.Data[0].ID != first.ID || page.NextCursor == "" {
		t.Fatalf("first refund page = %+v", page)
	}
	secondPage := api.do(http.MethodGet, "/v1/payments/"+payment.ID+"/refunds?limit=1&cursor="+page.NextCursor, nil)
	if secondPage.Status != http.StatusOK {
		t.Fatalf("second refund page status = %d body=%s", secondPage.Status, secondPage.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/refunds", secondPage)
	page = decodeRefundsPage(t, secondPage)
	if len(page.Data) != 1 || page.Data[0].ID != second.ID || page.NextCursor != "" {
		t.Fatalf("second refund page = %+v", page)
	}
}
