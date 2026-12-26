package domain

import (
	"errors"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

func mustMoney(t *testing.T, minor int64, currency string) Money {
	t.Helper()
	m, err := NewMoney(minor, currency)
	if err != nil {
		t.Fatalf("NewMoney(%d, %q) unexpected error = %v", minor, currency, err)
	}
	return m
}

func newTestPayment(t *testing.T) PaymentIntent {
	t.Helper()
	p, err := NewPaymentIntent("pay_1", "ten_1", "mer_1", "order-1", mustMoney(t, 100000, "EUR"), testNow)
	if err != nil {
		t.Fatalf("NewPaymentIntent() unexpected error = %v", err)
	}
	return p
}

func capturedTestPayment(t *testing.T) PaymentIntent {
	t.Helper()
	p := newTestPayment(t)
	p.Status = PaymentCaptured
	p.CapturedAmount = p.Amount
	p.Version = 5
	return p
}

func TestNewPaymentIntent(t *testing.T) {
	location := time.FixedZone("CET", 3600)
	now := time.Date(2026, 12, 25, 11, 0, 0, 0, location)

	p, err := NewPaymentIntent("pay_1", "ten_1", "mer_1", "order-1", mustMoney(t, 100000, "EUR"), now)
	if err != nil {
		t.Fatalf("NewPaymentIntent() unexpected error = %v", err)
	}
	if p.Status != PaymentCreated || p.Version != 1 {
		t.Fatalf("NewPaymentIntent() status/version = %s/%d, want CREATED/1", p.Status, p.Version)
	}
	if p.CapturedAmount.MinorUnits != 0 || p.RefundedAmount.MinorUnits != 0 {
		t.Fatalf("NewPaymentIntent() captured/refunded = %+v/%+v, want zero", p.CapturedAmount, p.RefundedAmount)
	}
	if p.CreatedAt.Location() != time.UTC || p.UpdatedAt.Location() != time.UTC {
		t.Fatalf("NewPaymentIntent() timestamps are not UTC: %v, %v", p.CreatedAt, p.UpdatedAt)
	}
	if !p.CreatedAt.Equal(now) {
		t.Fatalf("NewPaymentIntent() CreatedAt = %v, want %v", p.CreatedAt, now)
	}
}

func TestNewPaymentIntentRejectsInvalidInput(t *testing.T) {
	amount := mustMoney(t, 100000, "EUR")
	tests := []struct {
		name       string
		id         string
		tenantID   string
		merchantID string
		amount     Money
		wantErr    error
	}{
		{name: "missing id", id: "", tenantID: "ten_1", merchantID: "mer_1", amount: amount, wantErr: ErrInvalidArgument},
		{name: "missing tenant", id: "pay_1", tenantID: "", merchantID: "mer_1", amount: amount, wantErr: ErrInvalidArgument},
		{name: "missing merchant", id: "pay_1", tenantID: "ten_1", merchantID: "", amount: amount, wantErr: ErrInvalidArgument},
		{name: "zero amount", id: "pay_1", tenantID: "ten_1", merchantID: "mer_1", amount: Money{MinorUnits: 0, Currency: "EUR"}, wantErr: ErrInvalidAmount},
		{name: "negative amount", id: "pay_1", tenantID: "ten_1", merchantID: "mer_1", amount: Money{MinorUnits: -5, Currency: "EUR"}, wantErr: ErrInvalidAmount},
		{name: "unsupported currency", id: "pay_1", tenantID: "ten_1", merchantID: "mer_1", amount: Money{MinorUnits: 100, Currency: "XYZ"}, wantErr: ErrUnsupportedCurrency},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewPaymentIntent(tt.id, tt.tenantID, tt.merchantID, "order-1", tt.amount, testNow)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("NewPaymentIntent() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestAuthorizationSuccess(t *testing.T) {
	p := newTestPayment(t)
	if err := p.BeginAuthorization("att_1", testNow.Add(time.Second)); err != nil {
		t.Fatalf("BeginAuthorization() unexpected error = %v", err)
	}
	if p.Status != PaymentProcessing || p.Version != 2 {
		t.Fatalf("after BeginAuthorization status/version = %s/%d, want PROCESSING/2", p.Status, p.Version)
	}

	result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "stub_att_1"}
	if err := p.ApplyAuthorization("att_1", result, testNow.Add(2*time.Second)); err != nil {
		t.Fatalf("ApplyAuthorization() unexpected error = %v", err)
	}
	if p.Status != PaymentAuthorized || p.Version != 3 {
		t.Fatalf("after ApplyAuthorization status/version = %s/%d, want AUTHORIZED/3", p.Status, p.Version)
	}
	if !p.UpdatedAt.Equal(testNow.Add(2 * time.Second)) {
		t.Fatalf("UpdatedAt = %v, want %v", p.UpdatedAt, testNow.Add(2*time.Second))
	}
}

func TestAuthorizationDeclinedAndUnknown(t *testing.T) {
	tests := []struct {
		name       string
		result     AttemptResult
		wantStatus PaymentStatus
	}{
		{
			name:       "declined",
			result:     AttemptResult{Status: AttemptFailed, FailureClass: FailureDeclined},
			wantStatus: PaymentFailed,
		},
		{
			name:       "unknown outcome",
			result:     AttemptResult{Status: AttemptUnknown, FailureClass: FailureUnknownOutcome},
			wantStatus: PaymentUnknown,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newTestPayment(t)
			if err := p.BeginAuthorization("att_1", testNow); err != nil {
				t.Fatalf("BeginAuthorization() unexpected error = %v", err)
			}
			if err := p.ApplyAuthorization("att_1", tt.result, testNow); err != nil {
				t.Fatalf("ApplyAuthorization() unexpected error = %v", err)
			}
			if p.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s", p.Status, tt.wantStatus)
			}
		})
	}
}

func TestAuthorizationRejectsInvalidTransitions(t *testing.T) {
	t.Run("begin authorization on non CREATED payment", func(t *testing.T) {
		for _, status := range []PaymentStatus{
			PaymentProcessing, PaymentAuthorized, PaymentCaptured, PaymentFailed,
			PaymentCanceled, PaymentUnknown, PaymentPartiallyRefunded, PaymentRefunded,
		} {
			p := newTestPayment(t)
			p.Status = status
			if err := p.BeginAuthorization("att_1", testNow); !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("status %s: error = %v, want %v", status, err, ErrInvalidTransition)
			}
		}
	})

	t.Run("begin authorization twice", func(t *testing.T) {
		p := newTestPayment(t)
		if err := p.BeginAuthorization("att_1", testNow); err != nil {
			t.Fatalf("first BeginAuthorization() unexpected error = %v", err)
		}
		if err := p.BeginAuthorization("att_2", testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("second BeginAuthorization() error = %v, want %v", err, ErrInvalidTransition)
		}
	})

	t.Run("apply result on non PROCESSING payment", func(t *testing.T) {
		p := newTestPayment(t)
		result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref"}
		if err := p.ApplyAuthorization("att_1", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("error = %v, want %v", err, ErrInvalidTransition)
		}
	})

	t.Run("empty attempt id", func(t *testing.T) {
		p := newTestPayment(t)
		if err := p.BeginAuthorization("", testNow); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("error = %v, want %v", err, ErrInvalidArgument)
		}
	})
}

func TestApplyAuthorizationRejectsInvalidResults(t *testing.T) {
	tests := []struct {
		name   string
		result AttemptResult
	}{
		{name: "success without provider reference", result: AttemptResult{Status: AttemptSucceeded}},
		{name: "failure without failure class", result: AttemptResult{Status: AttemptFailed}},
		{name: "failure with unknown outcome class", result: AttemptResult{Status: AttemptFailed, FailureClass: FailureUnknownOutcome}},
		{name: "unknown with definitive class", result: AttemptResult{Status: AttemptUnknown, FailureClass: FailureDeclined}},
		{name: "pending result", result: AttemptResult{Status: AttemptPending}},
		{name: "empty status", result: AttemptResult{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newTestPayment(t)
			if err := p.BeginAuthorization("att_1", testNow); err != nil {
				t.Fatalf("BeginAuthorization() unexpected error = %v", err)
			}
			if err := p.ApplyAuthorization("att_1", tt.result, testNow); !errors.Is(err, ErrInvalidAttemptResult) {
				t.Fatalf("ApplyAuthorization() error = %v, want %v", err, ErrInvalidAttemptResult)
			}
			if p.Status != PaymentProcessing {
				t.Fatalf("status changed to %s after rejected result", p.Status)
			}
		})
	}
}

func TestUnknownBlocksIncompatibleOperations(t *testing.T) {
	p := newTestPayment(t)
	if err := p.BeginAuthorization("att_1", testNow); err != nil {
		t.Fatalf("BeginAuthorization() unexpected error = %v", err)
	}
	if err := p.ApplyAuthorization("att_1", AttemptResult{Status: AttemptUnknown, FailureClass: FailureUnknownOutcome}, testNow); err != nil {
		t.Fatalf("ApplyAuthorization() unexpected error = %v", err)
	}
	if err := p.BeginAuthorization("att_2", testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("authorize on UNKNOWN error = %v, want %v", err, ErrInvalidTransition)
	}
}

func TestApplyRefundSettled(t *testing.T) {
	t.Run("partial then full refund", func(t *testing.T) {
		p := capturedTestPayment(t)
		if err := p.ApplyRefundSettled(mustMoney(t, 25000, "EUR"), testNow); err != nil {
			t.Fatalf("first refund unexpected error = %v", err)
		}
		if p.Status != PaymentPartiallyRefunded || p.RefundedAmount.MinorUnits != 25000 {
			t.Fatalf("after first refund status/refunded = %s/%d", p.Status, p.RefundedAmount.MinorUnits)
		}
		if err := p.ApplyRefundSettled(mustMoney(t, 75000, "EUR"), testNow); err != nil {
			t.Fatalf("second refund unexpected error = %v", err)
		}
		if p.Status != PaymentRefunded || p.RefundedAmount.MinorUnits != 100000 {
			t.Fatalf("after second refund status/refunded = %s/%d", p.Status, p.RefundedAmount.MinorUnits)
		}
	})

	t.Run("refund above captured amount", func(t *testing.T) {
		p := capturedTestPayment(t)
		if err := p.ApplyRefundSettled(mustMoney(t, 60000, "EUR"), testNow); err != nil {
			t.Fatalf("first refund unexpected error = %v", err)
		}
		err := p.ApplyRefundSettled(mustMoney(t, 50000, "EUR"), testNow)
		if !errors.Is(err, ErrInsufficientAmount) {
			t.Fatalf("error = %v, want %v", err, ErrInsufficientAmount)
		}
		if p.RefundedAmount.MinorUnits != 60000 {
			t.Fatalf("refunded amount changed to %d after rejected refund", p.RefundedAmount.MinorUnits)
		}
	})

	t.Run("refund in wrong currency", func(t *testing.T) {
		p := capturedTestPayment(t)
		err := p.ApplyRefundSettled(mustMoney(t, 100, "USD"), testNow)
		if !errors.Is(err, ErrCurrencyMismatch) {
			t.Fatalf("error = %v, want %v", err, ErrCurrencyMismatch)
		}
	})

	t.Run("refund on non captured payment", func(t *testing.T) {
		p := newTestPayment(t)
		err := p.ApplyRefundSettled(mustMoney(t, 100, "EUR"), testNow)
		if !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("error = %v, want %v", err, ErrInvalidTransition)
		}
	})
}

func TestPaymentAttemptLifecycle(t *testing.T) {
	a, err := NewPaymentAttempt("att_1", "ten_1", "pay_1", "stub", OperationAuthorize, testNow)
	if err != nil {
		t.Fatalf("NewPaymentAttempt() unexpected error = %v", err)
	}
	if a.Status != AttemptPending || !a.CreatedAt.Equal(testNow) {
		t.Fatalf("NewPaymentAttempt() = %+v", a)
	}

	result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "stub_att_1"}
	if err := a.ApplyResult(result, testNow.Add(time.Second)); err != nil {
		t.Fatalf("ApplyResult() unexpected error = %v", err)
	}
	if a.Status != AttemptSucceeded || a.ProviderReference != "stub_att_1" {
		t.Fatalf("after ApplyResult attempt = %+v", a)
	}
	if err := a.ApplyResult(result, testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second ApplyResult() error = %v, want %v", err, ErrInvalidTransition)
	}
}

func TestNewPaymentAttemptRejectsInvalidInput(t *testing.T) {
	if _, err := NewPaymentAttempt("att_1", "ten_1", "pay_1", "stub", AttemptOperation("REFUND"), testNow); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid operation error = %v, want %v", err, ErrInvalidArgument)
	}
	if _, err := NewPaymentAttempt("", "ten_1", "pay_1", "stub", OperationAuthorize, testNow); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty id error = %v, want %v", err, ErrInvalidArgument)
	}
	if _, err := NewPaymentAttempt("att_1", "ten_1", "pay_1", "", OperationAuthorize, testNow); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty provider error = %v, want %v", err, ErrInvalidArgument)
	}
}

func TestSwitchPendingAttemptKeepsProcessingAndRejectsInvalidState(t *testing.T) {
	p := newTestPayment(t)
	if err := p.BeginAuthorization("att_1", testNow); err != nil {
		t.Fatalf("BeginAuthorization() unexpected error = %v", err)
	}
	version := p.Version
	if err := p.SwitchPendingAttempt(OperationAuthorize, "att_2", testNow.Add(time.Second)); err != nil {
		t.Fatalf("SwitchPendingAttempt() unexpected error = %v", err)
	}
	if p.Status != PaymentProcessing || p.PendingOperation != OperationAuthorize || p.PendingAttemptID != "att_2" || p.Version != version+1 {
		t.Fatalf("payment after switch = %+v", p)
	}
	if err := p.SwitchPendingAttempt(OperationAuthorize, "att_2", testNow); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("same attempt error = %v, want ErrInvalidArgument", err)
	}
	if err := p.SwitchPendingAttempt(OperationCapture, "att_3", testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("wrong operation error = %v, want ErrInvalidTransition", err)
	}
	if err := p.ApplyAuthorization("att_1", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref"}, testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("stale attempt settlement error = %v, want ErrInvalidTransition", err)
	}
	if err := p.ApplyAuthorization("att_2", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref"}, testNow); err != nil {
		t.Fatalf("ApplyAuthorization() after switch unexpected error = %v", err)
	}
	if p.Status != PaymentAuthorized || p.PendingAttemptID != "" {
		t.Fatalf("payment after settlement = %+v", p)
	}
}
