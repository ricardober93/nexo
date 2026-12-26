package application

import (
	"context"
	"errors"
	"testing"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

func unknownAuthorizationHarness(t *testing.T, key string) (*harness, domain.PaymentIntent) {
	t.Helper()
	h := newHarness(t)
	created := h.createPayment(t)
	h.gateway.results = append(h.gateway.results, providers.OperationResult{
		Status:       providers.StatusUnknown,
		FailureClass: providers.FailureUnknownOutcome,
	})
	result, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{
		TenantID:       "ten_1",
		PaymentID:      created.ID,
		IdempotencyKey: key,
	})
	if err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}
	if result.Payment.Status != domain.PaymentUnknown {
		t.Fatalf("payment status = %s, want UNKNOWN", result.Payment.Status)
	}
	return h, result.Payment
}

func TestResolvePaymentFromEvidenceAuthorizesIdempotently(t *testing.T) {
	h, payment := unknownAuthorizationHarness(t, "evidence-auth")
	cmd := ResolvePaymentCommand{
		TenantID:          "ten_1",
		PaymentID:         payment.ID,
		ProviderReference: "provider_ref_auth",
		Operation:         "AUTHORIZE",
		Outcome:           "AUTHORIZED",
	}
	if err := h.service.ResolveFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("ResolveFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetPayment(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if resolved.Status != domain.PaymentAuthorized {
		t.Fatalf("resolved payment = %+v, want AUTHORIZED", resolved)
	}
	attempts, err := h.service.ListAttempts(context.Background(), ListAttemptsQuery{TenantID: "ten_1", PaymentID: payment.ID})
	if err != nil {
		t.Fatalf("ListAttempts() unexpected error = %v", err)
	}
	if len(attempts.Data) != 1 || attempts.Data[0].Status != domain.AttemptSucceeded || attempts.Data[0].ProviderReference != "provider_ref_auth" {
		t.Fatalf("attempts = %+v", attempts.Data)
	}
	historyBefore := len(h.history.transitions)
	if err := h.service.ResolveFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("replay ResolveFromEvidence() unexpected error = %v", err)
	}
	if len(h.history.transitions) != historyBefore {
		t.Fatalf("replay duplicated history: %d -> %d", historyBefore, len(h.history.transitions))
	}
	if err := h.service.ResolveFromEvidence(context.Background(), ResolvePaymentCommand{
		TenantID: "ten_1", PaymentID: payment.ID, Operation: "AUTHORIZE", Outcome: "FAILED",
	}); !errors.Is(err, ErrEvidenceConflict) {
		t.Fatalf("conflicting evidence error = %v, want %v", err, ErrEvidenceConflict)
	}
}

func TestResolvePaymentFromEvidenceCapturesWithSingleLedgerEntry(t *testing.T) {
	h := newHarness(t)
	p := h.authorizedPayment(t)
	h.gateway.captureResults = append(h.gateway.captureResults, providers.OperationResult{
		Status:       providers.StatusUnknown,
		FailureClass: providers.FailureUnknownOutcome,
	})
	captured, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CapturePayment() unexpected error = %v", err)
	}
	if captured.Status != domain.PaymentUnknown {
		t.Fatalf("payment status = %s, want UNKNOWN", captured.Status)
	}
	cmd := ResolvePaymentCommand{
		TenantID:          "ten_1",
		PaymentID:         p.ID,
		ProviderReference: "provider_ref_capture",
		Operation:         "CAPTURE",
		Outcome:           "CAPTURED",
	}
	if err := h.service.ResolveFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("ResolveFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if resolved.Status != domain.PaymentCaptured || resolved.CapturedAmount.MinorUnits != 100000 {
		t.Fatalf("resolved payment = %+v, want CAPTURED", resolved)
	}
	if len(h.ledger.calls) != 1 {
		t.Fatalf("capture ledger calls = %d, want 1", len(h.ledger.calls))
	}
	if err := h.service.ResolveFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("replay ResolveFromEvidence() unexpected error = %v", err)
	}
	if len(h.ledger.calls) != 1 {
		t.Fatalf("replay duplicated ledger capture: %d", len(h.ledger.calls))
	}
}

func TestResolvePaymentFromEvidenceFailsUnknownAuthorization(t *testing.T) {
	h, payment := unknownAuthorizationHarness(t, "evidence-fail")
	if err := h.service.ResolveFromEvidence(context.Background(), ResolvePaymentCommand{
		TenantID:  "ten_1",
		PaymentID: payment.ID,
		Operation: "AUTHORIZE",
		Outcome:   "FAILED",
	}); err != nil {
		t.Fatalf("ResolveFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetPayment(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if resolved.Status != domain.PaymentFailed {
		t.Fatalf("resolved payment = %+v, want FAILED", resolved)
	}
	if len(h.ledger.calls) != 0 {
		t.Fatalf("failed evidence produced ledger entries: %d", len(h.ledger.calls))
	}
}
