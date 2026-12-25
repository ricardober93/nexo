package application

import (
	"context"
	"errors"
	"testing"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

var authorizeSuccess = providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_auth"}

func (h *harness) authorize(t *testing.T, paymentID string, result providers.OperationResult) domain.PaymentIntent {
	t.Helper()
	h.gateway.results = append(h.gateway.results, result)
	res, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: paymentID, IdempotencyKey: h.nextKey()})
	if err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}
	return res.Payment
}

func (h *harness) authorizedPayment(t *testing.T) domain.PaymentIntent {
	t.Helper()
	p := h.createPayment(t)
	return h.authorize(t, p.ID, authorizeSuccess)
}

func TestCapturePaymentSuccess(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.captureResults = []providers.OperationResult{{Status: providers.StatusSucceeded, ProviderReference: "ref_cap"}}

	got, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CapturePayment() unexpected error = %v", err)
	}
	if got.Status != domain.PaymentCaptured {
		t.Fatalf("status = %s, want CAPTURED", got.Status)
	}
	if got.CapturedAmount.MinorUnits != 100000 || got.CapturedAmount.Currency != "EUR" {
		t.Fatalf("captured amount = %+v, want 100000 EUR", got.CapturedAmount)
	}
	if len(h.gateway.captureCalls) != 1 {
		t.Fatalf("capture gateway calls = %d, want 1", len(h.gateway.captureCalls))
	}
	call := h.gateway.captureCalls[0]
	if call.ProviderID != "stub" || call.PaymentID != p.ID || call.Amount.MinorUnits != 100000 || call.Amount.Currency != "EUR" {
		t.Fatalf("capture gateway request = %+v", call)
	}
	if call.IdempotencyKey == "" {
		t.Fatal("capture idempotency key is empty")
	}
	if len(h.gateway.txOpenDuringCall) != 2 || h.gateway.txOpenDuringCall[0] != 0 || h.gateway.txOpenDuringCall[1] != 0 {
		t.Fatalf("provider calls happened inside a transaction: %v", h.gateway.txOpenDuringCall)
	}
	if h.uow.maxOpen != 1 {
		t.Fatalf("max open transactions = %d, want 1", h.uow.maxOpen)
	}

	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", call.IdempotencyKey)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Operation != domain.OperationCapture || attempt.Status != domain.AttemptSucceeded || attempt.ProviderReference != "ref_cap" {
		t.Fatalf("attempt = %+v", attempt)
	}
	last := h.history.transitions[len(h.history.transitions)-1]
	if last.Reason != "capture_succeeded" || last.To != domain.PaymentCaptured {
		t.Fatalf("last transition = %+v", last)
	}

	if _, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("second CapturePayment() error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if len(h.gateway.captureCalls) != 1 {
		t.Fatalf("capture gateway calls after second attempt = %d, want 1", len(h.gateway.captureCalls))
	}
}

func TestCapturePaymentRejectsPartialAmount(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	partial, err := domain.NewMoney(50000, "EUR")
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}

	_, err = h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, Amount: &partial})
	if !errors.Is(err, domain.ErrInvalidAmount) {
		t.Fatalf("CapturePayment() partial error = %v, want %v", err, domain.ErrInvalidAmount)
	}
	if len(h.gateway.captureCalls) != 0 {
		t.Fatalf("capture gateway calls = %d, want 0", len(h.gateway.captureCalls))
	}
	current, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if current.Status != domain.PaymentAuthorized || current.CapturedAmount.MinorUnits != 0 {
		t.Fatalf("payment changed after partial capture: %+v", current)
	}
}

func TestCapturePaymentRequiresAuthorizedPayment(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)

	_, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("CapturePayment() error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if len(h.gateway.captureCalls) != 0 {
		t.Fatalf("capture gateway calls = %d, want 0", len(h.gateway.captureCalls))
	}
}

func TestCapturePaymentDefinitiveFailureReturnsToAuthorized(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.captureResults = []providers.OperationResult{
		{Status: providers.StatusFailed, FailureClass: providers.FailureDeclined},
		{Status: providers.StatusSucceeded, ProviderReference: "ref_cap_2"},
	}

	failed, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("first CapturePayment() unexpected error = %v", err)
	}
	if failed.Status != domain.PaymentAuthorized || failed.CapturedAmount.MinorUnits != 0 {
		t.Fatalf("after declined capture status/captured = %s/%d, want AUTHORIZED/0", failed.Status, failed.CapturedAmount.MinorUnits)
	}
	firstAttempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", h.gateway.captureCalls[0].IdempotencyKey)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if firstAttempt.Status != domain.AttemptFailed || firstAttempt.FailureClass != domain.FailureDeclined {
		t.Fatalf("first capture attempt = %+v", firstAttempt)
	}

	captured, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("second CapturePayment() unexpected error = %v", err)
	}
	if captured.Status != domain.PaymentCaptured || captured.CapturedAmount.MinorUnits != 100000 {
		t.Fatalf("after retried capture status/captured = %s/%d, want CAPTURED/100000", captured.Status, captured.CapturedAmount.MinorUnits)
	}
	if len(h.gateway.captureCalls) != 2 {
		t.Fatalf("capture gateway calls = %d, want 2", len(h.gateway.captureCalls))
	}
}

func TestCapturePaymentUnknownBlocksOperations(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.captureResults = []providers.OperationResult{
		{Status: providers.StatusUnknown, FailureClass: providers.FailureUnknownOutcome},
	}

	unknown, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CapturePayment() unexpected error = %v", err)
	}
	if unknown.Status != domain.PaymentUnknown {
		t.Fatalf("status = %s, want UNKNOWN", unknown.Status)
	}
	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", h.gateway.captureCalls[0].IdempotencyKey)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Status != domain.AttemptUnknown || attempt.FailureClass != domain.FailureUnknownOutcome {
		t.Fatalf("capture attempt = %+v", attempt)
	}

	if _, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("capture on UNKNOWN error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if _, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("cancel on UNKNOWN error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if _, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("authorize on UNKNOWN error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if len(h.gateway.captureCalls) != 1 || len(h.gateway.cancelCalls) != 0 || len(h.gateway.calls) != 1 {
		t.Fatalf("gateway calls after UNKNOWN: capture=%d cancel=%d authorize=%d", len(h.gateway.captureCalls), len(h.gateway.cancelCalls), len(h.gateway.calls))
	}
}

func TestCapturePaymentNotFoundAndInvalidArguments(t *testing.T) {
	h := newHarness(t)

	if _, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: "pay_missing"}); !errors.Is(err, ErrPaymentNotFound) {
		t.Fatalf("missing payment error = %v, want %v", err, ErrPaymentNotFound)
	}
	if _, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{PaymentID: "pay_1"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("missing tenant error = %v, want %v", err, domain.ErrInvalidArgument)
	}
	if len(h.gateway.captureCalls) != 0 {
		t.Fatalf("capture gateway calls = %d, want 0", len(h.gateway.captureCalls))
	}
}

func TestCancelPaymentBeforeAuthorization(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)

	got, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CancelPayment() unexpected error = %v", err)
	}
	if got.Status != domain.PaymentCanceled || got.Version != 2 {
		t.Fatalf("status/version = %s/%d, want CANCELED/2", got.Status, got.Version)
	}
	if len(h.gateway.cancelCalls) != 0 || len(h.gateway.calls) != 0 {
		t.Fatalf("provider was called for a CREATED payment: cancel=%d authorize=%d", len(h.gateway.cancelCalls), len(h.gateway.calls))
	}
	if len(h.attempts.items) != 0 {
		t.Fatalf("attempts created = %d, want 0", len(h.attempts.items))
	}
	last := h.history.transitions[len(h.history.transitions)-1]
	if last.Reason != "canceled_before_authorization" || last.To != domain.PaymentCanceled {
		t.Fatalf("last transition = %+v", last)
	}

	if _, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("authorize on CANCELED error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if len(h.gateway.calls) != 0 {
		t.Fatalf("authorize gateway calls = %d, want 0", len(h.gateway.calls))
	}
}

func TestCancelPaymentAuthorized(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.cancelResults = []providers.OperationResult{{Status: providers.StatusSucceeded, ProviderReference: "ref_cancel"}}

	got, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CancelPayment() unexpected error = %v", err)
	}
	if got.Status != domain.PaymentCanceled {
		t.Fatalf("status = %s, want CANCELED", got.Status)
	}
	if len(h.gateway.cancelCalls) != 1 {
		t.Fatalf("cancel gateway calls = %d, want 1", len(h.gateway.cancelCalls))
	}
	call := h.gateway.cancelCalls[0]
	if call.ProviderID != "stub" || call.PaymentID != p.ID || call.IdempotencyKey == "" {
		t.Fatalf("cancel gateway request = %+v", call)
	}
	if len(h.gateway.txOpenDuringCall) != 2 || h.gateway.txOpenDuringCall[0] != 0 || h.gateway.txOpenDuringCall[1] != 0 {
		t.Fatalf("provider calls happened inside a transaction: %v", h.gateway.txOpenDuringCall)
	}
	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", call.IdempotencyKey)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Operation != domain.OperationCancel || attempt.Status != domain.AttemptSucceeded || attempt.ProviderReference != "ref_cancel" {
		t.Fatalf("attempt = %+v", attempt)
	}

	if _, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("second CancelPayment() error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if _, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("capture after cancel error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if len(h.gateway.cancelCalls) != 1 || len(h.gateway.captureCalls) != 0 {
		t.Fatalf("gateway calls after CANCELED: cancel=%d capture=%d", len(h.gateway.cancelCalls), len(h.gateway.captureCalls))
	}
}

func TestCancelPaymentFailureAndUnknown(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.cancelResults = []providers.OperationResult{
		{Status: providers.StatusFailed, FailureClass: providers.FailureDeclined},
		{Status: providers.StatusUnknown, FailureClass: providers.FailureUnknownOutcome},
	}

	failed, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("first CancelPayment() unexpected error = %v", err)
	}
	if failed.Status != domain.PaymentAuthorized {
		t.Fatalf("status after declined cancel = %s, want AUTHORIZED", failed.Status)
	}
	firstAttempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", h.gateway.cancelCalls[0].IdempotencyKey)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if firstAttempt.Status != domain.AttemptFailed || firstAttempt.FailureClass != domain.FailureDeclined {
		t.Fatalf("first cancel attempt = %+v", firstAttempt)
	}

	unknown, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("second CancelPayment() unexpected error = %v", err)
	}
	if unknown.Status != domain.PaymentUnknown {
		t.Fatalf("status after unknown cancel = %s, want UNKNOWN", unknown.Status)
	}
	if _, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: p.ID}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("cancel on UNKNOWN error = %v, want %v", err, domain.ErrInvalidTransition)
	}
}

func TestCancelPaymentNotFound(t *testing.T) {
	h := newHarness(t)
	if _, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{TenantID: "ten_1", PaymentID: "pay_missing"}); !errors.Is(err, ErrPaymentNotFound) {
		t.Fatalf("missing payment error = %v, want %v", err, ErrPaymentNotFound)
	}
	if _, err := h.service.CancelPayment(context.Background(), PaymentOperationCommand{PaymentID: "pay_1"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("missing tenant error = %v, want %v", err, domain.ErrInvalidArgument)
	}
}

func TestCapturePaymentPostsLedgerEntryInsideTransaction(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.captureResults = []providers.OperationResult{{Status: providers.StatusSucceeded, ProviderReference: "ref_cap_ledger"}}

	if _, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID}); err != nil {
		t.Fatalf("CapturePayment() unexpected error = %v", err)
	}
	if len(h.ledger.calls) != 1 {
		t.Fatalf("ledger calls = %d, want 1", len(h.ledger.calls))
	}
	call := h.ledger.calls[0]
	if call.TenantID != "ten_1" || call.PaymentID != p.ID || call.ProviderID != "stub" || call.MerchantID != "mer_1" {
		t.Fatalf("ledger command = %+v", call)
	}
	if call.CaptureOperationID == "" || call.CaptureOperationID != h.gateway.captureCalls[0].IdempotencyKey {
		t.Fatalf("ledger capture operation = %q, want attempt id %q", call.CaptureOperationID, h.gateway.captureCalls[0].IdempotencyKey)
	}
	if call.Amount.MinorUnits != 100000 || call.Amount.Currency != "EUR" {
		t.Fatalf("ledger amount = %+v, want 100000 EUR", call.Amount)
	}
	if call.Fee.MinorUnits != 3000 || call.Fee.Currency != "EUR" {
		t.Fatalf("ledger fee = %+v, want 3000 EUR", call.Fee)
	}
}

func TestCapturePaymentFailsWhenLedgerFails(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.captureResults = []providers.OperationResult{{Status: providers.StatusSucceeded, ProviderReference: "ref_cap_ledger_fail"}}
	ledgerErr := errors.New("ledger unavailable")
	h.ledger.err = ledgerErr

	_, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if !errors.Is(err, ledgerErr) {
		t.Fatalf("CapturePayment() error = %v, want %v", err, ledgerErr)
	}
	if len(h.ledger.calls) != 1 {
		t.Fatalf("ledger calls = %d, want 1", len(h.ledger.calls))
	}
}
