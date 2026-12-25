package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ledgerpostgres "github.com/ricardober93/nexo/internal/ledger/adapters/postgres"
	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/platform/clock"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	platformpostgres "github.com/ricardober93/nexo/internal/platform/postgres"
)

type ledgerPostingDTO struct {
	AccountID string   `json:"account_id"`
	Direction string   `json:"direction"`
	Amount    moneyDTO `json:"amount"`
}

type ledgerEntryDTO struct {
	ID          string             `json:"id"`
	PaymentID   string             `json:"payment_id"`
	Currency    string             `json:"currency"`
	SourceType  string             `json:"source_type"`
	SourceID    string             `json:"source_id"`
	ReversalOf  string             `json:"reversal_of"`
	Description string             `json:"description"`
	Postings    []ledgerPostingDTO `json:"postings"`
	CreatedAt   time.Time          `json:"created_at"`
}

type ledgerPageDTO struct {
	Data       []ledgerEntryDTO `json:"data"`
	NextCursor string           `json:"next_cursor"`
}

func decodeLedgerPage(t *testing.T, resp apiResponse) ledgerPageDTO {
	t.Helper()
	var page ledgerPageDTO
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		t.Fatalf("decode ledger page: %v; body=%s", err, resp.Body)
	}
	return page
}

func capturePayment(t *testing.T, api *apiClient, paymentID string) paymentDTO {
	t.Helper()
	resp := api.do(http.MethodPost, "/v1/payments/"+paymentID+"/capture", nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("capture status = %d, body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", resp)
	return decodePayment(t, resp)
}

func capturedPayment(t *testing.T, api *apiClient, merchantID string, minorUnits int64, reference string) paymentDTO {
	t.Helper()
	created := createPayment(t, api, merchantID, minorUnits, "EUR", reference)
	authorizePayment(t, api, created.ID)
	return capturePayment(t, api, created.ID)
}

func listLedgerEntries(t *testing.T, api *apiClient, query string) ledgerPageDTO {
	t.Helper()
	resp := api.do(http.MethodGet, "/v1/ledger/entries"+query, nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("list ledger entries status = %d, body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", resp)
	return decodeLedgerPage(t, resp)
}

func newLedgerServiceForTest(t *testing.T) *ledgerapplication.LedgerService {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	svc, err := ledgerapplication.NewLedgerService(ledgerapplication.Dependencies{
		Accounts:   ledgerpostgres.NewAccountRepository(pool),
		Entries:    ledgerpostgres.NewEntryRepository(pool),
		UnitOfWork: platformpostgres.NewUnitOfWork(pool),
		Clock:      clock.System{},
		IDs:        idgen.UUIDv7{},
	})
	if err != nil {
		t.Fatalf("NewLedgerService() unexpected error = %v", err)
	}
	return svc
}

func accountIDByType(t *testing.T, tenantID, accountType, scopeRef, currency string) string {
	t.Helper()
	return scalarString(t, `
		SELECT id FROM ledger_accounts
		WHERE tenant_id = $1 AND type = $2 AND scope_ref = $3 AND currency = $4`,
		tenantID, accountType, scopeRef, currency)
}

func execSQLErr(t *testing.T, query string, args ...any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, query, args...)
	return err
}

func runTx(t *testing.T, fn func(context.Context, pgx.Tx) error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func postingByAccount(t *testing.T, entry ledgerEntryDTO, accountID string) ledgerPostingDTO {
	t.Helper()
	for _, p := range entry.Postings {
		if p.AccountID == accountID {
			return p
		}
	}
	t.Fatalf("entry %s has no posting for account %s: %+v", entry.ID, accountID, entry.Postings)
	return ledgerPostingDTO{}
}

func sumPostings(t *testing.T, entry ledgerEntryDTO, direction string) int64 {
	t.Helper()
	var total int64
	for _, p := range entry.Postings {
		if p.Direction == direction {
			if p.Amount.Currency != entry.Currency {
				t.Fatalf("posting currency = %s, want %s", p.Amount.Currency, entry.Currency)
			}
			total += p.Amount.MinorUnits
		}
	}
	return total
}

func TestCapturePostsBalancedLedgerEntry(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-ledger-capture")
	if payment.Status != "CAPTURED" || payment.CapturedAmount.MinorUnits != 100000 {
		t.Fatalf("captured payment = %+v", payment)
	}

	page := listLedgerEntries(t, api, "?payment_id="+payment.ID)
	if len(page.Data) != 1 {
		t.Fatalf("entries for payment = %d, want 1; page=%+v", len(page.Data), page)
	}
	entry := page.Data[0]
	attemptID := scalarString(t, `
		SELECT id FROM payments_attempts
		WHERE tenant_id = $1 AND payment_id = $2 AND operation = 'CAPTURE' AND status = 'SUCCEEDED'`,
		tenantID, payment.ID)
	if entry.SourceType != "capture" || entry.SourceID != attemptID || entry.PaymentID != payment.ID {
		t.Fatalf("entry metadata = %+v, want capture of attempt %s", entry, attemptID)
	}
	if entry.Currency != "EUR" || entry.ReversalOf != "" {
		t.Fatalf("entry currency/reversal = %s/%q", entry.Currency, entry.ReversalOf)
	}
	if len(entry.Postings) != 3 {
		t.Fatalf("postings = %d, want 3; entry=%+v", len(entry.Postings), entry)
	}
	if debits, credits := sumPostings(t, entry, "DEBIT"), sumPostings(t, entry, "CREDIT"); debits != 100000 || credits != 100000 {
		t.Fatalf("entry debits/credits = %d/%d, want 100000/100000", debits, credits)
	}

	clearingID := accountIDByType(t, tenantID, "PROVIDER_CLEARING", "stub", "EUR")
	merchantAccountID := accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")
	feeAccountID := accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")

	clearing := postingByAccount(t, entry, clearingID)
	if clearing.Direction != "DEBIT" || clearing.Amount.MinorUnits != 100000 {
		t.Fatalf("clearing posting = %+v, want DEBIT 100000", clearing)
	}
	merchantPosting := postingByAccount(t, entry, merchantAccountID)
	if merchantPosting.Direction != "CREDIT" || merchantPosting.Amount.MinorUnits != 97000 {
		t.Fatalf("merchant posting = %+v, want CREDIT 97000", merchantPosting)
	}
	feePosting := postingByAccount(t, entry, feeAccountID)
	if feePosting.Direction != "CREDIT" || feePosting.Amount.MinorUnits != 3000 {
		t.Fatalf("fee posting = %+v, want CREDIT 3000", feePosting)
	}

	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 1 {
		t.Fatalf("journal entries in db = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1`, tenantID); got != 3 {
		t.Fatalf("postings in db = %d, want 3", got)
	}

	svc := newLedgerServiceForTest(t)
	ctx := context.Background()
	balances := map[string]int64{}
	for _, accountID := range []string{clearingID, merchantAccountID, feeAccountID} {
		balance, err := svc.AccountBalance(ctx, tenantID, accountID)
		if err != nil {
			t.Fatalf("AccountBalance(%s) unexpected error = %v", accountID, err)
		}
		if balance.Currency != "EUR" {
			t.Fatalf("balance currency = %s, want EUR", balance.Currency)
		}
		balances[accountID] = balance.MinorUnits
	}
	if balances[clearingID] != 100000 || balances[merchantAccountID] != 97000 || balances[feeAccountID] != 3000 {
		t.Fatalf("account balances = %+v", balances)
	}

	// ledger:read scope is required for API keys.
	ledgerKey := createTestAPIKey(t, api, api.token, merchantID, []string{"ledger:read"})
	allowed := api.doWithAPIKey(http.MethodGet, "/v1/ledger/entries?payment_id="+payment.ID, nil, ledgerKey.Secret)
	if allowed.Status != http.StatusOK {
		t.Fatalf("ledger:read key status = %d, body=%s", allowed.Status, allowed.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", allowed)
	paymentsKey := createTestAPIKey(t, api, api.token, merchantID, []string{"payments:read"})
	denied := api.doWithAPIKey(http.MethodGet, "/v1/ledger/entries", nil, paymentsKey.Secret)
	if denied.Status != http.StatusForbidden {
		t.Fatalf("payments:read key on ledger status = %d, want 403; body=%s", denied.Status, denied.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", denied)
}

func TestLedgerReplayDoesNotDuplicate(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-ledger-replay")

	page := listLedgerEntries(t, api, "?payment_id="+payment.ID)
	if len(page.Data) != 1 {
		t.Fatalf("entries = %d, want 1", len(page.Data))
	}
	original := page.Data[0]

	svc := newLedgerServiceForTest(t)
	replay, err := svc.RecordCapture(context.Background(), ledgerapplication.RecordCaptureCommand{
		TenantID:           tenantID,
		PaymentID:          payment.ID,
		CaptureOperationID: original.SourceID,
		ProviderID:         "stub",
		MerchantID:         merchantID,
		Amount:             ledgerdomain.Money{MinorUnits: 100000, Currency: "EUR"},
		Fee:                ledgerdomain.Money{MinorUnits: 3000, Currency: "EUR"},
	})
	if err != nil {
		t.Fatalf("RecordCapture() replay unexpected error = %v", err)
	}
	if replay.ID != original.ID {
		t.Fatalf("replay entry id = %s, want %s", replay.ID, original.ID)
	}
	if len(replay.Postings) != 3 {
		t.Fatalf("replay postings = %d, want 3", len(replay.Postings))
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 1 {
		t.Fatalf("entries after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1`, tenantID); got != 3 {
		t.Fatalf("postings after replay = %d, want 3", got)
	}

	// A direct duplicate insert for the same source is rejected by the unique
	// reference constraint without adding postings.
	err = execSQLErr(t, `
		INSERT INTO ledger_journal_entries (
			id, tenant_id, currency, source_type, source_id, payment_id,
			reversal_of, description, created_at
		) VALUES ($1, $2, 'EUR', 'capture', $3, $4, '', 'duplicate', now())`,
		"lje_dup_"+tenantID, tenantID, original.SourceID, payment.ID)
	if err == nil {
		t.Fatal("duplicate source insert succeeded, want unique violation")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "duplicate key") &&
		!strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Fatalf("duplicate source insert error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 1 {
		t.Fatalf("entries after duplicate insert = %d, want 1", got)
	}
}

func TestLedgerCaptureFailureRollsBackPayment(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID, "NEXO_CAPTURE_FEE_FIXED_MINOR=200000")
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-ledger-failure")
	authorizePayment(t, api, created.ID)

	captureResp := api.do(http.MethodPost, "/v1/payments/"+created.ID+"/capture", nil)
	if captureResp.Status != http.StatusInternalServerError {
		t.Fatalf("capture with invalid fee status = %d, want 500; body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
	if problem := decodeProblem(t, captureResp); problem.Code != "INTERNAL_ERROR" {
		t.Fatalf("capture failure problem = %+v", problem)
	}

	getResp := api.do(http.MethodGet, "/v1/payments/"+created.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d, body=%s", getResp.Status, getResp.Body)
	}
	payment := decodePayment(t, getResp)
	if payment.Status == "CAPTURED" || payment.CapturedAmount.MinorUnits != 0 {
		t.Fatalf("payment was captured despite ledger failure: %+v", payment)
	}
	if payment.Status != "PROCESSING" {
		t.Fatalf("payment status after rolled back settlement = %s, want PROCESSING", payment.Status)
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID); got != "PROCESSING" {
		t.Fatalf("stored payment status = %s, want PROCESSING", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 0 {
		t.Fatalf("journal entries after failed capture = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1`, tenantID); got != 0 {
		t.Fatalf("postings after failed capture = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND operation = 'CAPTURE' AND status = 'PENDING'`, tenantID, created.ID); got != 1 {
		t.Fatalf("pending capture attempts = %d, want 1", got)
	}
}

func TestLedgerDatabaseConstraintsAndImmutability(t *testing.T) {
	tenantID := uniqueTenantID(t)
	otherTenant := uniqueTenantID(t)
	suffix := strings.TrimPrefix(tenantID, "ten_")
	clearingID := "lac_clear_" + suffix
	merchantID := "lac_merchant_" + suffix
	feeID := "lac_fee_" + suffix
	usdID := "lac_usd_" + suffix
	otherAccountID := "lac_other_" + suffix

	err := runTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_accounts (id, tenant_id, type, scope_ref, currency, created_at) VALUES
			($1, $5, 'PROVIDER_CLEARING', 'stub', 'EUR', now()),
			($2, $5, 'MERCHANT_PAYABLE', 'mer_1', 'EUR', now()),
			($3, $5, 'PLATFORM_FEE_REVENUE', 'platform', 'EUR', now()),
			($4, $5, 'PROVIDER_CLEARING', 'stub', 'USD', now()),
			($6, $7, 'PROVIDER_CLEARING', 'stub', 'EUR', now())`,
			clearingID, merchantID, feeID, usdID, tenantID, otherAccountID, otherTenant); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert ledger accounts: %v", err)
	}

	entryID := "lje_balanced_" + suffix
	err = runTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_journal_entries (
				id, tenant_id, currency, source_type, source_id, payment_id,
				reversal_of, description, created_at
			) VALUES ($1, $2, 'EUR', 'capture', $3, 'pay_1', '', 'capture', now())`,
			entryID, tenantID, "att_"+suffix); err != nil {
			return err
		}
		for i, p := range []struct {
			account   string
			direction string
			amount    int64
		}{
			{clearingID, "DEBIT", 100000},
			{merchantID, "CREDIT", 97000},
			{feeID, "CREDIT", 3000},
		} {
			if _, err := tx.Exec(ctx, `
				INSERT INTO ledger_postings (id, tenant_id, entry_id, account_id, direction, amount_minor)
				VALUES ($1, $2, $3, $4, $5, $6)`,
				fmt.Sprintf("lpo_%s_%d", suffix, i), tenantID, entryID, p.account, p.direction, p.amount); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert balanced entry: %v", err)
	}

	// Immutability: UPDATE and DELETE on entries, postings and accounts fail.
	immutableStatements := []struct {
		name  string
		query string
		args  []any
	}{
		{"update entry", `UPDATE ledger_journal_entries SET description = 'changed' WHERE tenant_id = $1 AND id = $2`, []any{tenantID, entryID}},
		{"delete entry", `DELETE FROM ledger_journal_entries WHERE tenant_id = $1 AND id = $2`, []any{tenantID, entryID}},
		{"update posting", `UPDATE ledger_postings SET amount_minor = 1 WHERE tenant_id = $1 AND entry_id = $2`, []any{tenantID, entryID}},
		{"delete posting", `DELETE FROM ledger_postings WHERE tenant_id = $1 AND entry_id = $2`, []any{tenantID, entryID}},
		{"update account", `UPDATE ledger_accounts SET scope_ref = 'changed' WHERE tenant_id = $1 AND id = $2`, []any{tenantID, clearingID}},
	}
	for _, stmt := range immutableStatements {
		if err := execSQLErr(t, stmt.query, stmt.args...); err == nil {
			t.Fatalf("%s succeeded, want immutability error", stmt.name)
		} else if !strings.Contains(strings.ToLower(err.Error()), "immutable") {
			t.Fatalf("%s error = %v, want immutable", stmt.name, err)
		}
	}

	// Unbalanced entry is rejected at commit and leaves no rows.
	unbalancedID := "lje_unbalanced_" + suffix
	err = runTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_journal_entries (
				id, tenant_id, currency, source_type, source_id, payment_id,
				reversal_of, description, created_at
			) VALUES ($1, $2, 'EUR', 'capture', $3, 'pay_1', '', 'unbalanced', now())`,
			unbalancedID, tenantID, "att_unbalanced_"+suffix); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_postings (id, tenant_id, entry_id, account_id, direction, amount_minor)
			VALUES ($1, $2, $3, $4, 'DEBIT', 100000), ($5, $2, $3, $6, 'CREDIT', 97000)`,
			"lpo_unb_1_"+suffix, tenantID, unbalancedID, clearingID, "lpo_unb_2_"+suffix, merchantID); err != nil {
			return err
		}
		return nil
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unbalanced") {
		t.Fatalf("unbalanced entry commit error = %v, want unbalanced", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND id = $2`, tenantID, unbalancedID); got != 0 {
		t.Fatalf("unbalanced entry persisted: %d", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1 AND entry_id = $2`, tenantID, unbalancedID); got != 0 {
		t.Fatalf("unbalanced postings persisted: %d", got)
	}

	// Posting in an account of another currency is rejected.
	mixedID := "lje_mixed_" + suffix
	err = runTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_journal_entries (
				id, tenant_id, currency, source_type, source_id, payment_id,
				reversal_of, description, created_at
			) VALUES ($1, $2, 'EUR', 'capture', $3, 'pay_1', '', 'mixed', now())`,
			mixedID, tenantID, "att_mixed_"+suffix); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_postings (id, tenant_id, entry_id, account_id, direction, amount_minor)
			VALUES ($1, $2, $3, $4, 'DEBIT', 100), ($5, $2, $3, $6, 'CREDIT', 100)`,
			"lpo_mix_1_"+suffix, tenantID, mixedID, clearingID, "lpo_mix_2_"+suffix, usdID); err != nil {
			return err
		}
		return nil
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "currency") {
		t.Fatalf("mixed currency error = %v, want currency mismatch", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND id = $2`, tenantID, mixedID); got != 0 {
		t.Fatalf("mixed currency entry persisted: %d", got)
	}

	// Posting against an account of another tenant is rejected.
	foreignID := "lje_foreign_" + suffix
	err = runTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_journal_entries (
				id, tenant_id, currency, source_type, source_id, payment_id,
				reversal_of, description, created_at
			) VALUES ($1, $2, 'EUR', 'capture', $3, 'pay_1', '', 'foreign', now())`,
			foreignID, tenantID, "att_foreign_"+suffix); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_postings (id, tenant_id, entry_id, account_id, direction, amount_minor)
			VALUES ($1, $2, $3, $4, 'DEBIT', 100)`,
			"lpo_for_1_"+suffix, tenantID, foreignID, otherAccountID); err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		t.Fatal("posting against another tenant account succeeded")
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND id = $2`, tenantID, foreignID); got != 0 {
		t.Fatalf("foreign account entry persisted: %d", got)
	}

	// Non-positive posting amount is rejected by the check constraint.
	if err := execSQLErr(t, `
		INSERT INTO ledger_postings (id, tenant_id, entry_id, account_id, direction, amount_minor)
		VALUES ($1, $2, $3, $4, 'DEBIT', 0)`,
		"lpo_zero_"+suffix, tenantID, entryID, clearingID); err == nil {
		t.Fatal("zero amount posting succeeded")
	}

	// The original balanced entry is intact.
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1 AND entry_id = $2`, tenantID, entryID); got != 3 {
		t.Fatalf("original postings after rejected mutations = %d, want 3", got)
	}
}

func TestLedgerListFiltersPaginationAndTenantIsolation(t *testing.T) {
	tenantA := uniqueTenantID(t)
	apiA := startAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)
	paymentA1 := capturedPayment(t, apiA, merchantA, 100000, "order-ledger-a1")
	paymentA2 := capturedPayment(t, apiA, merchantA, 200000, "order-ledger-a2")

	tenantB := uniqueTenantID(t)
	apiB := startAPI(t, tenantB)
	merchantB := seedTenant(t, tenantB)
	paymentB := capturedPayment(t, apiB, merchantB, 50000, "order-ledger-b1")

	allA := listLedgerEntries(t, apiA, "")
	if len(allA.Data) != 2 {
		t.Fatalf("tenant A entries = %d, want 2; page=%+v", len(allA.Data), allA)
	}
	if allA.Data[0].PaymentID != paymentA1.ID || allA.Data[1].PaymentID != paymentA2.ID {
		t.Fatalf("tenant A entries not chronological: %s, %s", allA.Data[0].PaymentID, allA.Data[1].PaymentID)
	}
	if allA.Data[0].CreatedAt.After(allA.Data[1].CreatedAt) {
		t.Fatalf("entries not ordered by created_at")
	}

	byPayment := listLedgerEntries(t, apiA, "?payment_id="+paymentA2.ID)
	if len(byPayment.Data) != 1 || byPayment.Data[0].PaymentID != paymentA2.ID {
		t.Fatalf("filter by payment = %+v", byPayment)
	}
	merchantAccountA := accountIDByType(t, tenantA, "MERCHANT_PAYABLE", merchantA, "EUR")
	byAccount := listLedgerEntries(t, apiA, "?account_id="+merchantAccountA)
	if len(byAccount.Data) != 2 {
		t.Fatalf("filter by merchant account = %d, want 2", len(byAccount.Data))
	}
	bySource := listLedgerEntries(t, apiA, "?source_id="+allA.Data[0].SourceID)
	if len(bySource.Data) != 1 || bySource.Data[0].ID != allA.Data[0].ID {
		t.Fatalf("filter by source = %+v", bySource)
	}

	firstPage := listLedgerEntries(t, apiA, "?limit=1")
	if len(firstPage.Data) != 1 || firstPage.Data[0].ID != allA.Data[0].ID || firstPage.NextCursor == "" {
		t.Fatalf("first page = %+v", firstPage)
	}
	secondPage := listLedgerEntries(t, apiA, "?limit=1&cursor="+firstPage.NextCursor)
	if len(secondPage.Data) != 1 || secondPage.Data[0].ID != allA.Data[1].ID || secondPage.NextCursor != "" {
		t.Fatalf("second page = %+v", secondPage)
	}

	now := time.Now().UTC()
	from := now.Add(-time.Hour).Format(time.RFC3339)
	to := now.Add(time.Hour).Format(time.RFC3339)
	if page := listLedgerEntries(t, apiA, "?from="+from+"&to="+to); len(page.Data) != 2 {
		t.Fatalf("period window entries = %d, want 2", len(page.Data))
	}
	future := now.Add(24 * time.Hour).Format(time.RFC3339)
	if page := listLedgerEntries(t, apiA, "?from="+future); len(page.Data) != 0 {
		t.Fatalf("future window entries = %d, want 0", len(page.Data))
	}
	if page := listLedgerEntries(t, apiA, "?to="+now.Add(-24*time.Hour).Format(time.RFC3339)); len(page.Data) != 0 {
		t.Fatalf("past window entries = %d, want 0", len(page.Data))
	}

	// Tenant B only sees its own entry and filtering by tenant A payment leaks nothing.
	allB := listLedgerEntries(t, apiB, "")
	if len(allB.Data) != 1 || allB.Data[0].PaymentID != paymentB.ID {
		t.Fatalf("tenant B entries = %+v", allB)
	}
	crossPayment := listLedgerEntries(t, apiB, "?payment_id="+paymentA1.ID)
	if len(crossPayment.Data) != 0 {
		t.Fatalf("tenant B sees tenant A entries: %+v", crossPayment.Data)
	}

	// Invalid query parameters and foreign tenant_id return 400.
	badLimit := apiA.do(http.MethodGet, "/v1/ledger/entries?limit=0", nil)
	if badLimit.Status != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d, want 400", badLimit.Status)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", badLimit)
	badCursor := apiA.do(http.MethodGet, "/v1/ledger/entries?cursor=not-base64", nil)
	if badCursor.Status != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d, want 400", badCursor.Status)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", badCursor)
	badFrom := apiA.do(http.MethodGet, "/v1/ledger/entries?from=not-a-date", nil)
	if badFrom.Status != http.StatusBadRequest {
		t.Fatalf("bad from status = %d, want 400", badFrom.Status)
	}
	badPeriod := apiA.do(http.MethodGet, "/v1/ledger/entries?from="+to+"&to="+from, nil)
	if badPeriod.Status != http.StatusBadRequest {
		t.Fatalf("bad period status = %d, want 400", badPeriod.Status)
	}
	foreignTenant := apiA.do(http.MethodGet, "/v1/ledger/entries?tenant_id="+tenantB, nil)
	if foreignTenant.Status != http.StatusBadRequest {
		t.Fatalf("foreign tenant_id status = %d, want 400; body=%s", foreignTenant.Status, foreignTenant.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/ledger/entries", foreignTenant)
	matchingTenant := apiA.do(http.MethodGet, "/v1/ledger/entries?tenant_id="+tenantA, nil)
	if matchingTenant.Status != http.StatusOK {
		t.Fatalf("matching tenant_id status = %d, want 200", matchingTenant.Status)
	}

	// RLS: without app.tenant_id the ledger tables expose no rows, and tenant
	// context only exposes the matching tenant rows.
	ensureRLSProbeRole(t)
	tables := []string{"ledger_accounts", "ledger_journal_entries", "ledger_postings"}
	for _, table := range tables {
		wantA := scalarInt(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, tenantA)
		if wantA == 0 {
			t.Fatalf("expected tenant A rows in %s", table)
		}
		if got := probeCount(t, table, ""); got != 0 {
			t.Fatalf("probe without app.tenant_id sees %d rows in %s, want 0", got, table)
		}
		if got := probeCount(t, table, tenantA); got != wantA {
			t.Fatalf("probe with tenant A sees %d rows in %s, want %d", got, table, wantA)
		}
		if got := probeCountWhere(t, table, tenantA, "tenant_id = $1", tenantB); got != 0 {
			t.Fatalf("probe with tenant A sees %d tenant B rows in %s", got, table)
		}
	}
	if err := probeExec(t, tenantA, `
		INSERT INTO ledger_accounts (id, tenant_id, type, scope_ref, currency, created_at)
		VALUES ('lac_denied', $1, 'PROVIDER_CLEARING', 'stub', 'EUR', now())`, tenantB); err == nil {
		t.Fatal("RLS allowed inserting a ledger account for a foreign tenant")
	} else if !strings.Contains(strings.ToLower(err.Error()), "row-level security") {
		t.Fatalf("foreign ledger insert error = %v, want row-level security", err)
	}
}

func TestLedgerReversalRestoresBalances(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-ledger-reversal")

	page := listLedgerEntries(t, api, "?payment_id="+payment.ID)
	if len(page.Data) != 1 {
		t.Fatalf("entries = %d, want 1", len(page.Data))
	}
	original := page.Data[0]

	svc := newLedgerServiceForTest(t)
	ctx := context.Background()
	reversal, err := svc.ReverseEntry(ctx, ledgerapplication.ReverseEntryCommand{
		TenantID: tenantID,
		EntryID:  original.ID,
		Reason:   "duplicate capture",
	})
	if err != nil {
		t.Fatalf("ReverseEntry() unexpected error = %v", err)
	}
	if reversal.ReversalOf != original.ID || reversal.SourceType != "reversal" || reversal.SourceID != original.ID {
		t.Fatalf("reversal metadata = %+v", reversal)
	}
	if reversal.PaymentID != payment.ID || reversal.Currency != "EUR" || len(reversal.Postings) != 3 {
		t.Fatalf("reversal = %+v", reversal)
	}
	reversalPostings := make([]ledgerPostingDTO, 0, len(reversal.Postings))
	for _, p := range reversal.Postings {
		reversalPostings = append(reversalPostings, ledgerPostingDTO{
			AccountID: p.AccountID,
			Direction: string(p.Direction),
			Amount:    moneyDTO{MinorUnits: p.Amount.MinorUnits, Currency: p.Amount.Currency},
		})
	}
	reversalView := ledgerEntryDTO{Currency: reversal.Currency, Postings: reversalPostings}
	if debits, credits := sumPostings(t, reversalView, "DEBIT"), sumPostings(t, reversalView, "CREDIT"); debits != 100000 || credits != 100000 {
		t.Fatalf("reversal debits/credits = %d/%d, want 100000/100000", debits, credits)
	}

	originalByAccount := map[string]ledgerPostingDTO{}
	for _, p := range original.Postings {
		originalByAccount[p.AccountID] = p
	}
	for _, p := range reversal.Postings {
		o, ok := originalByAccount[p.AccountID]
		if !ok {
			t.Fatalf("reversal posting account %s not in original", p.AccountID)
		}
		if string(p.Direction) == o.Direction || p.Amount.MinorUnits != o.Amount.MinorUnits || p.Amount.Currency != o.Amount.Currency {
			t.Fatalf("reversal posting = %+v, original = %+v", p, o)
		}
	}

	clearingID := accountIDByType(t, tenantID, "PROVIDER_CLEARING", "stub", "EUR")
	merchantAccountID := accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")
	feeAccountID := accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")
	for _, accountID := range []string{clearingID, merchantAccountID, feeAccountID} {
		balance, err := svc.AccountBalance(ctx, tenantID, accountID)
		if err != nil {
			t.Fatalf("AccountBalance() unexpected error = %v", err)
		}
		if balance.MinorUnits != 0 {
			t.Fatalf("balance after reversal = %d, want 0", balance.MinorUnits)
		}
	}

	again, err := svc.ReverseEntry(ctx, ledgerapplication.ReverseEntryCommand{
		TenantID: tenantID,
		EntryID:  original.ID,
		Reason:   "duplicate capture",
	})
	if err != nil {
		t.Fatalf("ReverseEntry() replay unexpected error = %v", err)
	}
	if again.ID != reversal.ID {
		t.Fatalf("replayed reversal id = %s, want %s", again.ID, reversal.ID)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1`, tenantID); got != 2 {
		t.Fatalf("entries after reversal = %d, want 2", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_postings WHERE tenant_id = $1`, tenantID); got != 6 {
		t.Fatalf("postings after reversal = %d, want 6", got)
	}

	after := listLedgerEntries(t, api, "?payment_id="+payment.ID)
	if len(after.Data) != 2 || after.Data[0].ID != original.ID || after.Data[1].ID != reversal.ID {
		t.Fatalf("entries after reversal = %+v", after.Data)
	}
}
