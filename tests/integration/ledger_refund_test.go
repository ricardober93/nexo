package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
)

func TestLedgerRefundCompensatingEntriesAndReplay(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-ledger-refund")

	clearingID := accountIDByType(t, tenantID, "PROVIDER_CLEARING", "stub", "EUR")
	merchantAccountID := accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")
	feeAccountID := accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")

	svc := newLedgerServiceForTest(t)
	ctx := context.Background()
	firstRefundID := "ref_first_" + tenantID
	firstCmd := ledgerapplication.RecordRefundCommand{
		TenantID:              tenantID,
		PaymentID:             payment.ID,
		RefundID:              firstRefundID,
		ProviderID:            "stub",
		MerchantID:            merchantID,
		Amount:                ledgerdomain.Money{MinorUnits: 25000, Currency: "EUR"},
		CapturedAmount:        ledgerdomain.Money{MinorUnits: 100000, Currency: "EUR"},
		CapturedFee:           ledgerdomain.Money{MinorUnits: 3000, Currency: "EUR"},
		AlreadyRefundedAmount: ledgerdomain.Money{Currency: "EUR"},
		AlreadyReversedFee:    ledgerdomain.Money{Currency: "EUR"},
	}
	first, err := svc.RecordRefund(ctx, firstCmd)
	if err != nil {
		t.Fatalf("first RecordRefund() unexpected error = %v", err)
	}
	if first.SourceType != ledgerdomain.SourceRefund || first.SourceID != firstRefundID ||
		first.PaymentID != payment.ID || first.Currency != "EUR" || first.ReversalOf != "" {
		t.Fatalf("first refund metadata = %+v", first)
	}
	if !first.IsBalanced() || len(first.Postings) != 3 {
		t.Fatalf("first refund entry = %+v", first)
	}

	firstDTO := ledgerEntryDTO{
		Currency: first.Currency,
		Postings: []ledgerPostingDTO{
			{AccountID: clearingID, Direction: "CREDIT", Amount: moneyDTO{MinorUnits: 25000, Currency: "EUR"}},
			{AccountID: merchantAccountID, Direction: "DEBIT", Amount: moneyDTO{MinorUnits: 24250, Currency: "EUR"}},
			{AccountID: feeAccountID, Direction: "DEBIT", Amount: moneyDTO{MinorUnits: 750, Currency: "EUR"}},
		},
	}
	if got := postingByAccount(t, firstDTO, clearingID); !containsPosting(first, got.AccountID, got.Direction, got.Amount.MinorUnits) {
		t.Fatalf("first refund has no clearing posting %+v", got)
	}
	if !containsPosting(first, merchantAccountID, "DEBIT", 24250) {
		t.Fatalf("first refund has no merchant debit 24250: %+v", first.Postings)
	}
	if !containsPosting(first, feeAccountID, "DEBIT", 750) {
		t.Fatalf("first refund has no fee debit 750: %+v", first.Postings)
	}

	// Replaying the same refund returns the existing entry without new postings.
	replay, err := svc.RecordRefund(ctx, firstCmd)
	if err != nil {
		t.Fatalf("first replay RecordRefund() unexpected error = %v", err)
	}
	if replay.ID != first.ID || len(replay.Postings) != 3 {
		t.Fatalf("first refund replay = %+v, want id %s", replay, first.ID)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 2 {
		t.Fatalf("entries after capture and first refund replay = %d, want 2", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1`, tenantID); got != 6 {
		t.Fatalf("postings after first refund replay = %d, want 6", got)
	}

	// The unique (tenant_id, source_type, source_id) constraint rejects a
	// second entry for the same refund reference.
	err = execSQLErr(t, `
		INSERT INTO ledger_journal_entries (
			id, tenant_id, currency, source_type, source_id, payment_id,
			reversal_of, description, created_at
		) VALUES ($1, $2, 'EUR', 'refund', $3, $4, '', 'duplicate refund', now())`,
		"lje_dup_refund_"+tenantID, tenantID, firstRefundID, payment.ID)
	if err == nil {
		t.Fatal("duplicate refund source insert succeeded, want unique violation")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "duplicate key") &&
		!strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Fatalf("duplicate refund source error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 2 {
		t.Fatalf("entries after duplicate refund insert = %d, want 2", got)
	}

	secondRefundID := "ref_second_" + tenantID
	secondCmd := ledgerapplication.RecordRefundCommand{
		TenantID:              tenantID,
		PaymentID:             payment.ID,
		RefundID:              secondRefundID,
		ProviderID:            "stub",
		MerchantID:            merchantID,
		Amount:                ledgerdomain.Money{MinorUnits: 75000, Currency: "EUR"},
		CapturedAmount:        ledgerdomain.Money{MinorUnits: 100000, Currency: "EUR"},
		CapturedFee:           ledgerdomain.Money{MinorUnits: 3000, Currency: "EUR"},
		AlreadyRefundedAmount: ledgerdomain.Money{MinorUnits: 25000, Currency: "EUR"},
		AlreadyReversedFee:    ledgerdomain.Money{MinorUnits: 750, Currency: "EUR"},
	}
	second, err := svc.RecordRefund(ctx, secondCmd)
	if err != nil {
		t.Fatalf("second RecordRefund() unexpected error = %v", err)
	}
	if second.SourceType != ledgerdomain.SourceRefund || second.SourceID != secondRefundID || !second.IsBalanced() || len(second.Postings) != 3 {
		t.Fatalf("second refund entry = %+v", second)
	}
	if !containsPosting(second, clearingID, "CREDIT", 75000) {
		t.Fatalf("second refund has no clearing credit 75000: %+v", second.Postings)
	}
	if !containsPosting(second, merchantAccountID, "DEBIT", 72750) {
		t.Fatalf("second refund has no merchant debit 72750: %+v", second.Postings)
	}
	if !containsPosting(second, feeAccountID, "DEBIT", 2250) {
		t.Fatalf("second refund has no fee debit 2250: %+v", second.Postings)
	}

	replaySecond, err := svc.RecordRefund(ctx, secondCmd)
	if err != nil {
		t.Fatalf("second replay RecordRefund() unexpected error = %v", err)
	}
	if replaySecond.ID != second.ID || len(replaySecond.Postings) != 3 {
		t.Fatalf("second refund replay = %+v, want id %s", replaySecond, second.ID)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 3 {
		t.Fatalf("entries after second refund replay = %d, want 3", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1`, tenantID); got != 9 {
		t.Fatalf("postings after second refund replay = %d, want 9", got)
	}

	// After the full refund, all three accounts are back to zero.
	for _, accountID := range []string{clearingID, merchantAccountID, feeAccountID} {
		balance, err := svc.AccountBalance(ctx, tenantID, accountID)
		if err != nil {
			t.Fatalf("AccountBalance(%s) unexpected error = %v", accountID, err)
		}
		if balance.MinorUnits != 0 || balance.Currency != "EUR" {
			t.Fatalf("balance after full refund = %+v, want 0 EUR", balance)
		}
	}

	// The API exposes capture and both refund entries in chronological order.
	page := listLedgerEntries(t, api, "?payment_id="+payment.ID)
	if len(page.Data) != 3 {
		t.Fatalf("entries for refunded payment = %d, want 3; page=%+v", len(page.Data), page)
	}
	wantTypes := []string{"capture", "refund", "refund"}
	wantSources := []string{page.Data[0].SourceID, firstRefundID, secondRefundID}
	seen := map[string]bool{}
	for i, entry := range page.Data {
		if entry.SourceType != wantTypes[i] || entry.SourceID != wantSources[i] {
			t.Fatalf("entry %d = type %s source %s, want %s/%s", i, entry.SourceType, entry.SourceID, wantTypes[i], wantSources[i])
		}
		if debits, credits := sumPostings(t, entry, "DEBIT"), sumPostings(t, entry, "CREDIT"); debits != credits {
			t.Fatalf("entry %d unbalanced: %d/%d", i, debits, credits)
		}
		key := entry.SourceType + ":" + entry.SourceID
		if seen[key] {
			t.Fatalf("duplicate entry reference %s", key)
		}
		seen[key] = true
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND source_type = 'refund'`, tenantID); got != 2 {
		t.Fatalf("refund entries in db = %d, want 2", got)
	}
}

func containsPosting(entry ledgerdomain.JournalEntry, accountID, direction string, minor int64) bool {
	for _, p := range entry.Postings {
		if p.AccountID == accountID && string(p.Direction) == direction &&
			p.Amount.MinorUnits == minor && p.Amount.Currency == entry.Currency {
			return true
		}
	}
	return false
}

func TestLedgerRefundEndpointStillRequiresLedgerScope(t *testing.T) {
	// The refund flow is not exposed over HTTP yet; the ledger query endpoint
	// continues to enforce ledger:read for API keys after refunds exist.
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-ledger-refund-scope")

	svc := newLedgerServiceForTest(t)
	if _, err := svc.RecordRefund(context.Background(), ledgerapplication.RecordRefundCommand{
		TenantID:              tenantID,
		PaymentID:             payment.ID,
		RefundID:              "ref_scope_" + tenantID,
		ProviderID:            "stub",
		MerchantID:            merchantID,
		Amount:                ledgerdomain.Money{MinorUnits: 25000, Currency: "EUR"},
		CapturedAmount:        ledgerdomain.Money{MinorUnits: 100000, Currency: "EUR"},
		CapturedFee:           ledgerdomain.Money{MinorUnits: 3000, Currency: "EUR"},
		AlreadyRefundedAmount: ledgerdomain.Money{Currency: "EUR"},
		AlreadyReversedFee:    ledgerdomain.Money{Currency: "EUR"},
	}); err != nil {
		t.Fatalf("RecordRefund() unexpected error = %v", err)
	}

	ledgerKey := createTestAPIKey(t, api, api.token, merchantID, []string{"ledger:read"})
	allowed := api.doWithAPIKey(http.MethodGet, "/v1/ledger/entries?payment_id="+payment.ID, nil, ledgerKey.Secret)
	if allowed.Status != http.StatusOK {
		t.Fatalf("ledger:read key status = %d, body=%s", allowed.Status, allowed.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", allowed)
	page := decodeLedgerPage(t, allowed)
	if len(page.Data) != 2 || page.Data[1].SourceType != "refund" {
		t.Fatalf("refund entry not visible through ledger API: %+v", page.Data)
	}
	paymentsKey := createTestAPIKey(t, api, api.token, merchantID, []string{"payments:read"})
	denied := api.doWithAPIKey(http.MethodGet, "/v1/ledger/entries", nil, paymentsKey.Secret)
	if denied.Status != http.StatusForbidden {
		t.Fatalf("payments:read key on ledger status = %d, want 403", denied.Status)
	}
}
