package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	ledgerpostgres "github.com/ricardober93/nexo/internal/ledger/adapters/postgres"
	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	paymenthttp "github.com/ricardober93/nexo/internal/payments/adapters/http"
	paymentpostgres "github.com/ricardober93/nexo/internal/payments/adapters/postgres"
	paymentapplication "github.com/ricardober93/nexo/internal/payments/application"
	paymentdomain "github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/clock"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/outbox"
	platformpostgres "github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/providers"
	"github.com/ricardober93/nexo/internal/providers/adapters/stub"
)

func providersConfigJSONWithTimeout(provider, baseURL string, timeoutMS int) string {
	cfg := []providers.ProviderConfig{{
		ID:        provider,
		BaseURL:   baseURL,
		TimeoutMS: timeoutMS,
		Capabilities: providers.Capabilities{
			ProviderID:     provider,
			Currencies:     []string{"EUR", "USD"},
			Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
			MinAmountMinor: 1,
			MaxAmountMinor: 1_000_000_000_000,
		},
	}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func newPaymentServiceForTest(t *testing.T) *paymentapplication.PaymentService {
	t.Helper()
	return newPaymentServiceForTestWithGateway(t, stub.New())
}

func newPaymentServiceForTestWithGateway(t *testing.T, gateway providers.Gateway) *paymentapplication.PaymentService {
	t.Helper()
	return newPaymentServiceForTestConfig(t, gateway, ledgerapplication.DefaultCaptureFeeBPS, ledgerapplication.DefaultCaptureFeeFixedMinor)
}

func newPaymentServiceForTestConfig(t *testing.T, gateway providers.Gateway, feeBPS, feeFixed int64) *paymentapplication.PaymentService {
	t.Helper()
	return newPaymentServiceForTestWithEvents(t, gateway, feeBPS, feeFixed, nil)
}

func newPaymentServiceForTestWithEvents(t *testing.T, gateway providers.Gateway, feeBPS, feeFixed int64, events paymentapplication.EventPublisher) *paymentapplication.PaymentService {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	uow := platformpostgres.NewUnitOfWork(pool)
	ledgerService, err := ledgerapplication.NewLedgerService(ledgerapplication.Dependencies{
		Accounts:   ledgerpostgres.NewAccountRepository(pool),
		Entries:    ledgerpostgres.NewEntryRepository(pool),
		UnitOfWork: uow,
		Clock:      clock.System{},
		IDs:        idgen.UUIDv7{},
	})
	if err != nil {
		t.Fatalf("NewLedgerService() unexpected error = %v", err)
	}
	fees, err := ledgerapplication.NewFeeSchedule(feeBPS, feeFixed, nil)
	if err != nil {
		t.Fatalf("NewFeeSchedule() unexpected error = %v", err)
	}
	if events == nil {
		events = outbox.NewPublisher(pool)
	}
	svc, err := paymentapplication.NewPaymentService(paymentapplication.Dependencies{
		Payments:           paymentpostgres.NewPaymentRepository(pool),
		Attempts:           paymentpostgres.NewAttemptRepository(pool),
		History:            paymentpostgres.NewHistoryRepository(pool),
		Merchants:          identitypostgres.NewMerchantDirectory(pool),
		UnitOfWork:         uow,
		Clock:              clock.System{},
		IDs:                idgen.UUIDv7{},
		Gateway:            gateway,
		DefaultProviderID:  "alpha-pay",
		Idempotency:        paymentpostgres.NewIdempotencyStore(pool),
		ProviderOperations: paymentpostgres.NewProviderOperationRepository(pool),
		Refunds:            paymentpostgres.NewRefundRepository(pool),
		Events:             events,
		Presenter:          paymenthttp.Presenter{},
		Ledger:             ledgerService,
		Fees:               fees,
	})
	if err != nil {
		t.Fatalf("NewPaymentService() unexpected error = %v", err)
	}
	return svc
}

type blockingRefundGateway struct {
	*stub.Gateway
	started chan context.Context
	release chan struct{}
}

func (g *blockingRefundGateway) Refund(ctx context.Context, req providers.RefundRequest) (providers.OperationResult, error) {
	g.started <- ctx
	<-g.release
	if err := ctx.Err(); err != nil {
		return providers.OperationResult{}, &providers.Error{
			Class:   providers.ErrorClassUnknownOutcome,
			Code:    "CONTEXT_DONE",
			Message: err.Error(),
		}
	}
	return g.Gateway.Refund(ctx, req)
}

func TestRefundRecoverySettlesUnknownFromProviderStatus(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-recovery-settled")

	sim.setFault(t, providerID, map[string]any{
		"operation": "REFUND",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	unknownResp := postRefund(t, api, payment.ID, newKey("recovery-refund"), 40000, "lost response")
	if unknownResp.Status != http.StatusAccepted {
		t.Fatalf("unknown refund status = %d, want 202 body=%s", unknownResp.Status, unknownResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", unknownResp)
	unknown := decodeRefund(t, unknownResp)
	if unknown.Status != "UNKNOWN" || unknown.ReservedAmount.MinorUnits != 40000 {
		t.Fatalf("unknown refund = %+v", unknown)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("refund ledger entries before recovery = %d, want 0", got)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
	)
	waitFor(t, 10*time.Second, "unknown refund settled from provider status", func() bool {
		status := scalarString(t, `SELECT status FROM payments_refunds WHERE tenant_id = $1 AND id = $2`, tenantID, unknown.ID)
		entries := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID)
		events := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID)
		return status == "SUCCEEDED" && entries == 1 && events == 1
	})

	getRefundResp := api.do(http.MethodGet, "/v1/refunds/"+unknown.ID, nil)
	if getRefundResp.Status != http.StatusOK {
		t.Fatalf("get refund status = %d body=%s", getRefundResp.Status, getRefundResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/refunds/{id}", getRefundResp)
	resolved := decodeRefund(t, getRefundResp)
	if resolved.Status != "SUCCEEDED" || resolved.ReservedAmount.MinorUnits != 0 || resolved.ProviderReference == "" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	if resolved.ProviderReference != "alpha-pay_ref_"+unknown.ID {
		t.Fatalf("provider reference = %q, want alpha-pay_ref_%s", resolved.ProviderReference, unknown.ID)
	}
	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	gotPayment := decodePayment(t, getPaymentResp)
	if gotPayment.Status != "PARTIALLY_REFUNDED" || gotPayment.RefundedAmount.MinorUnits != 40000 {
		t.Fatalf("payment after recovery = %+v", gotPayment)
	}
	if got := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != 0 {
		t.Fatalf("reserved amount after recovery = %d, want 0", got)
	}
	entries := ledgerEntriesForPayment(t, api, payment.ID)
	refundEntries := refundLedgerEntries(entries)
	if len(refundEntries) != 1 {
		t.Fatalf("refund ledger entries = %d, want 1", len(refundEntries))
	}
	assertBalancedEntry(t, refundEntries[0])
	// 40000 over 100000 with 3000 fee -> fee reversal 1200, net 38800.
	if p := postingByAccount(t, refundEntries[0], accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")); p.Direction != "DEBIT" || p.Amount.MinorUnits != 1200 {
		t.Fatalf("fee posting = %+v, want DEBIT 1200", p)
	}
	if p := postingByAccount(t, refundEntries[0], accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")); p.Direction != "DEBIT" || p.Amount.MinorUnits != 38800 {
		t.Fatalf("merchant posting = %+v, want DEBIT 38800", p)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events = %d, want 1", got)
	}

	// Processing the same evidence twice does not duplicate state, ledger entry
	// or event.
	svc := newPaymentServiceForTest(t)
	if err := svc.ResolveRefundFromEvidence(context.Background(), paymentapplication.ResolveRefundCommand{
		TenantID:          tenantID,
		RefundID:          unknown.ID,
		ProviderReference: resolved.ProviderReference,
		Outcome:           "SETTLED",
	}); err != nil {
		t.Fatalf("replay ResolveRefundFromEvidence() unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund ledger entries after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM payments_refunds WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refunds after replay = %d, want 1", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestRefundRecoveryReleasesReservationWhenProviderNotFound(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSONWithTimeout(providerID, sim.baseURL, 200),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-recovery-not-found")

	// The provider waits longer than the gateway timeout before storing the
	// operation, so the client sees UNKNOWN while the provider never processed it.
	sim.setFault(t, providerID, map[string]any{
		"operation":  "REFUND",
		"mode":       "LATENCY",
		"remaining":  1,
		"latency_ms": 1000,
	})
	unknownResp := postRefund(t, api, payment.ID, newKey("recovery-latency"), 40000, "timeout")
	if unknownResp.Status != http.StatusAccepted {
		t.Fatalf("unknown refund status = %d, want 202 body=%s", unknownResp.Status, unknownResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", unknownResp)
	unknown := decodeRefund(t, unknownResp)
	if unknown.Status != "UNKNOWN" || unknown.ReservedAmount.MinorUnits != 40000 {
		t.Fatalf("unknown refund = %+v", unknown)
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != "CAPTURED" {
		t.Fatalf("payment status after timeout = %s, want CAPTURED", got)
	}
	if got := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != 40000 {
		t.Fatalf("reserved amount after timeout = %d, want 40000", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'REFUND' AND payment_id = $2`, providerID, payment.ID); got != 0 {
		t.Fatalf("provider stored %d refund operations, want 0", got)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
	)
	waitFor(t, 10*time.Second, "unknown refund released after NOT_FOUND evidence", func() bool {
		status := scalarString(t, `SELECT status FROM payments_refunds WHERE tenant_id = $1 AND id = $2`, tenantID, unknown.ID)
		reserved := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		return status == "FAILED" && reserved == 0
	})

	getRefundResp := api.do(http.MethodGet, "/v1/refunds/"+unknown.ID, nil)
	if getRefundResp.Status != http.StatusOK {
		t.Fatalf("get refund status = %d", getRefundResp.Status)
	}
	resolved := decodeRefund(t, getRefundResp)
	if resolved.Status != "FAILED" || resolved.ReservedAmount.MinorUnits != 0 {
		t.Fatalf("resolved refund = %+v, want FAILED without reservation", resolved)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("refund ledger entries after release = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type LIKE 'payment.%refunded.v1'`, tenantID, payment.ID); got != 0 {
		t.Fatalf("refund events after release = %d, want 0", got)
	}

	// The released amount is available again for a full refund.
	fullResp := postRefund(t, api, payment.ID, newKey("recovery-full-refund"), 100000, "full after release")
	if fullResp.Status != http.StatusCreated {
		t.Fatalf("full refund after release status = %d body=%s", fullResp.Status, fullResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", fullResp)
	if got := decodeRefund(t, fullResp); got.Status != "SUCCEEDED" {
		t.Fatalf("full refund = %+v", got)
	}
	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	if got := decodePayment(t, getPaymentResp); got.Status != "REFUNDED" || got.RefundedAmount.MinorUnits != 100000 {
		t.Fatalf("payment after full refund = %+v", got)
	}

	// Replaying the FAILED evidence after the refund is FAILED is a no-op.
	svc := newPaymentServiceForTest(t)
	if err := svc.ResolveRefundFromEvidence(context.Background(), paymentapplication.ResolveRefundCommand{
		TenantID: tenantID,
		RefundID: unknown.ID,
		Outcome:  "FAILED",
	}); err != nil {
		t.Fatalf("replay failed evidence unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund ledger entries = %d, want 1 (only the full refund)", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestRefundResolutionThroughReconciliationContract(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, sim, providerID := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-contract")

	sim.setFault(t, providerID, map[string]any{
		"operation": "REFUND",
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	unknownResp := postRefund(t, api, payment.ID, newKey("contract-unknown"), 25000, "lost response")
	if unknownResp.Status != http.StatusAccepted {
		t.Fatalf("unknown refund status = %d, want 202 body=%s", unknownResp.Status, unknownResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/refunds", unknownResp)
	unknown := decodeRefund(t, unknownResp)
	if unknown.Status != "UNKNOWN" {
		t.Fatalf("unknown refund = %+v", unknown)
	}

	svc := newPaymentServiceForTest(t)
	cmd := paymentapplication.ResolvePaymentCommand{
		TenantID:          tenantID,
		PaymentID:         payment.ID,
		ProviderReference: "alpha-pay_ref_" + unknown.ID,
		Operation:         "REFUND",
		Outcome:           "REFUND_SETTLED",
		RefundID:          unknown.ID,
	}
	if err := svc.ResolveFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("ResolveFromEvidence() unexpected error = %v", err)
	}
	getRefundResp := api.do(http.MethodGet, "/v1/refunds/"+unknown.ID, nil)
	if getRefundResp.Status != http.StatusOK {
		t.Fatalf("get refund status = %d", getRefundResp.Status)
	}
	resolved := decodeRefund(t, getRefundResp)
	if resolved.Status != "SUCCEEDED" || resolved.ReservedAmount.MinorUnits != 0 || resolved.ProviderReference != cmd.ProviderReference {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund ledger entries = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events = %d, want 1", got)
	}

	// Same evidence twice: no duplicate state, ledger or event.
	if err := svc.ResolveFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("replay ResolveFromEvidence() unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund ledger entries after replay = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events after replay = %d, want 1", got)
	}
}

func TestRefundSettlementSurvivesCallerCancellation(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, _ := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-cancel-after-reservation")

	gateway := &blockingRefundGateway{
		Gateway: stub.New(),
		started: make(chan context.Context, 1),
		release: make(chan struct{}),
	}
	svc := newPaymentServiceForTestWithGateway(t, gateway)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type refundResult struct {
		refund paymentdomain.Refund
		err    error
	}
	done := make(chan refundResult, 1)
	go func() {
		refund, err := svc.RefundPayment(ctx, paymentapplication.RefundPaymentCommand{
			TenantID:       tenantID,
			PaymentID:      payment.ID,
			IdempotencyKey: newKey("cancel-after-reservation"),
			Amount:         paymentdomain.Money{MinorUnits: 40000, Currency: "EUR"},
			Reason:         "caller disconnect",
		})
		done <- refundResult{refund: refund, err: err}
	}()

	var providerCtx context.Context
	select {
	case providerCtx = <-gateway.started:
	case <-time.After(10 * time.Second):
		t.Fatal("provider refund call was not reached")
	}
	// The reservation is committed and visible as PROCESSING before the
	// provider call, matching a request that dies mid-flight.
	if got := scalarString(t, `SELECT status FROM payments_refunds WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != "PROCESSING" {
		t.Fatalf("refund status before provider call = %s, want PROCESSING", got)
	}
	if got := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != 40000 {
		t.Fatalf("reserved amount before provider call = %d, want 40000", got)
	}

	cancel()
	select {
	case <-providerCtx.Done():
		t.Fatalf("post-reservation context was cancelled with the caller: %v", providerCtx.Err())
	case <-time.After(100 * time.Millisecond):
	}
	close(gateway.release)

	var res refundResult
	select {
	case res = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RefundPayment did not settle after caller cancellation")
	}
	if res.err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", res.err)
	}
	if res.refund.Status != paymentdomain.RefundSucceeded || res.refund.ReservedAmount.MinorUnits != 0 {
		t.Fatalf("refund after cancellation = %+v", res.refund)
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != "PARTIALLY_REFUNDED" {
		t.Fatalf("payment status after cancellation = %s, want PARTIALLY_REFUNDED", got)
	}
	if got := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != 0 {
		t.Fatalf("reserved amount after settlement = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("refund ledger entries = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID); got != 1 {
		t.Fatalf("partially_refunded events = %d, want 1", got)
	}
}

func TestRefundRecoveryRetriesStuckProcessingRefund(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-stuck-processing")

	// Simulate a crash after the reservation transaction committed but before
	// the provider call: a PROCESSING refund holding 40000 of the capture.
	refundID := "ref_" + strings.TrimPrefix(newKey("stuck"), "key_")
	now := time.Now().UTC()
	if err := execSQLErr(t, `
		INSERT INTO payments_refunds (
			id, tenant_id, payment_id, provider_id, amount_minor, currency,
			status, provider_reference, failure_class, reason, created_at, updated_at
		) VALUES ($1, $2, $3, $4, 40000, 'EUR', 'PROCESSING', '', '', 'stuck before provider call', $5, $5)`,
		refundID, tenantID, payment.ID, providerID, now); err != nil {
		t.Fatalf("insert stuck refund: %v", err)
	}
	if err := execSQLErr(t, `
		UPDATE payments_payment_intents
		SET refunded_reserved_minor = refunded_reserved_minor + 40000,
		    version = version + 1,
		    updated_at = $1
		WHERE tenant_id = $2 AND id = $3`,
		now, tenantID, payment.ID); err != nil {
		t.Fatalf("reserve stuck refund amount: %v", err)
	}

	worker := startWorker(t,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_RECOVERY_INTERVAL_MS=50",
		"NEXO_RECOVERY_BATCH_SIZE=10",
	)
	waitFor(t, 10*time.Second, "stuck PROCESSING refund recovered through stable key", func() bool {
		status := scalarString(t, `SELECT status FROM payments_refunds WHERE tenant_id = $1 AND id = $2`, tenantID, refundID)
		reserved := scalarInt(t, `SELECT refunded_reserved_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID)
		entries := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'refund'`, tenantID, payment.ID)
		events := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1'`, tenantID, payment.ID)
		return status == "SUCCEEDED" && reserved == 0 && entries == 1 && events == 1
	})

	getRefundResp := api.do(http.MethodGet, "/v1/refunds/"+refundID, nil)
	if getRefundResp.Status != http.StatusOK {
		t.Fatalf("get refund status = %d body=%s", getRefundResp.Status, getRefundResp.Body)
	}
	resolved := decodeRefund(t, getRefundResp)
	if resolved.Status != "SUCCEEDED" || resolved.ProviderReference != providerID+"_ref_"+refundID {
		t.Fatalf("resolved stuck refund = %+v, want provider ref %s_ref_%s", resolved, providerID, refundID)
	}
	getPaymentResp := api.do(http.MethodGet, "/v1/payments/"+payment.ID, nil)
	if getPaymentResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getPaymentResp.Status)
	}
	gotPayment := decodePayment(t, getPaymentResp)
	if gotPayment.Status != "PARTIALLY_REFUNDED" || gotPayment.RefundedAmount.MinorUnits != 40000 {
		t.Fatalf("payment after stuck refund recovery = %+v", gotPayment)
	}
	if got := scalarInt(t, `SELECT count(*) FROM simulator.simulator_operations WHERE provider_id = $1 AND operation = 'REFUND' AND idempotency_key = $2`, providerID, refundID); got != 1 {
		t.Fatalf("provider refund operations for stable key = %d, want 1", got)
	}
	if err := worker.stop(); err != nil {
		t.Fatalf("worker graceful stop error = %v", err)
	}
}

func TestRefundUsesPostedCaptureFeeAfterFeeConfigChange(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, _ := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-refund-fee-config-change")

	// The capture used 300 bps (fee 3000). The refund service is built with a
	// different fee configuration (500 bps + 100 fixed); it must still reverse
	// the fee actually posted in the capture entry.
	svc := newPaymentServiceForTestConfig(t, stub.New(), 500, 100)
	refund, err := svc.RefundPayment(context.Background(), paymentapplication.RefundPaymentCommand{
		TenantID:       tenantID,
		PaymentID:      payment.ID,
		IdempotencyKey: newKey("fee-config-change-full-refund"),
		Amount:         paymentdomain.Money{MinorUnits: 100000, Currency: "EUR"},
		Reason:         "full refund after fee config change",
	})
	if err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", err)
	}
	if refund.Status != paymentdomain.RefundSucceeded {
		t.Fatalf("refund = %+v", refund)
	}

	entries := ledgerEntriesForPayment(t, api, payment.ID)
	refundEntries := refundLedgerEntries(entries)
	if len(refundEntries) != 1 {
		t.Fatalf("refund ledger entries = %d, want 1", len(refundEntries))
	}
	entry := refundEntries[0]
	assertBalancedEntry(t, entry)
	if p := postingByAccount(t, entry, accountIDByType(t, tenantID, "PLATFORM_FEE_REVENUE", "platform", "EUR")); p.Direction != "DEBIT" || p.Amount.MinorUnits != 3000 {
		t.Fatalf("fee posting = %+v, want DEBIT 3000 (posted capture fee)", p)
	}
	if p := postingByAccount(t, entry, accountIDByType(t, tenantID, "MERCHANT_PAYABLE", merchantID, "EUR")); p.Direction != "DEBIT" || p.Amount.MinorUnits != 97000 {
		t.Fatalf("merchant posting = %+v, want DEBIT 97000", p)
	}
	if p := postingByAccount(t, entry, accountIDByType(t, tenantID, "PROVIDER_CLEARING", "alpha-pay", "EUR")); p.Direction != "CREDIT" || p.Amount.MinorUnits != 100000 {
		t.Fatalf("clearing posting = %+v, want CREDIT 100000", p)
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, payment.ID); got != "REFUNDED" {
		t.Fatalf("payment status after full refund = %s, want REFUNDED", got)
	}
}
