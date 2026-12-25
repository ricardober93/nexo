package domain

import (
	"errors"
	"testing"
	"time"
)

func authorizedTestPayment(t *testing.T) PaymentIntent {
	t.Helper()
	p := newTestPayment(t)
	if err := p.BeginAuthorization("att_auth", testNow); err != nil {
		t.Fatalf("BeginAuthorization() unexpected error = %v", err)
	}
	if err := p.ApplyAuthorization("att_auth", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_auth"}, testNow); err != nil {
		t.Fatalf("ApplyAuthorization() unexpected error = %v", err)
	}
	return p
}

func TestCaptureSuccess(t *testing.T) {
	p := authorizedTestPayment(t)
	amount := p.Amount

	if err := p.BeginCapture("att_cap", amount, testNow.Add(time.Second)); err != nil {
		t.Fatalf("BeginCapture() unexpected error = %v", err)
	}
	if p.Status != PaymentProcessing || p.PendingOperation != OperationCapture || p.PendingAttemptID != "att_cap" {
		t.Fatalf("after BeginCapture status/pending = %s/%s/%s", p.Status, p.PendingOperation, p.PendingAttemptID)
	}

	result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cap"}
	if err := p.ApplyCapture("att_cap", result, testNow.Add(2*time.Second)); err != nil {
		t.Fatalf("ApplyCapture() unexpected error = %v", err)
	}
	if p.Status != PaymentCaptured {
		t.Fatalf("status = %s, want CAPTURED", p.Status)
	}
	if p.CapturedAmount.MinorUnits != 100000 || p.CapturedAmount.Currency != "EUR" {
		t.Fatalf("captured amount = %+v, want 100000 EUR", p.CapturedAmount)
	}
	if p.PendingOperation != "" || p.PendingAttemptID != "" {
		t.Fatalf("pending operation not cleared: %s/%s", p.PendingOperation, p.PendingAttemptID)
	}
}

func TestCaptureRejectsPartialOrWrongAmount(t *testing.T) {
	tests := []struct {
		name    string
		amount  Money
		wantErr error
	}{
		{name: "partial amount", amount: mustMoney(t, 50000, "EUR"), wantErr: ErrInvalidAmount},
		{name: "amount above authorized", amount: mustMoney(t, 150000, "EUR"), wantErr: ErrInvalidAmount},
		{name: "wrong currency", amount: mustMoney(t, 100000, "USD"), wantErr: ErrCurrencyMismatch},
		{name: "zero amount", amount: Money{MinorUnits: 0, Currency: "EUR"}, wantErr: ErrInvalidAmount},
		{name: "negative amount", amount: Money{MinorUnits: -1, Currency: "EUR"}, wantErr: ErrInvalidAmount},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := authorizedTestPayment(t)
			version := p.Version
			err := p.BeginCapture("att_cap", tt.amount, testNow)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("BeginCapture() error = %v, want %v", err, tt.wantErr)
			}
			if p.Status != PaymentAuthorized || p.Version != version {
				t.Fatalf("payment changed after rejected capture: status=%s version=%d", p.Status, p.Version)
			}
		})
	}
}

func TestCaptureRejectsInvalidTransitions(t *testing.T) {
	t.Run("capture on non AUTHORIZED payment", func(t *testing.T) {
		for _, status := range []PaymentStatus{
			PaymentCreated, PaymentProcessing, PaymentCaptured, PaymentFailed,
			PaymentCanceled, PaymentUnknown, PaymentPartiallyRefunded, PaymentRefunded,
		} {
			p := authorizedTestPayment(t)
			p.Status = status
			if err := p.BeginCapture("att_cap", p.Amount, testNow); !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("status %s: error = %v, want %v", status, err, ErrInvalidTransition)
			}
		}
	})

	t.Run("second capture after CAPTURED", func(t *testing.T) {
		p := authorizedTestPayment(t)
		if err := p.BeginCapture("att_cap_1", p.Amount, testNow); err != nil {
			t.Fatalf("first BeginCapture() unexpected error = %v", err)
		}
		if err := p.ApplyCapture("att_cap_1", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_1"}, testNow); err != nil {
			t.Fatalf("first ApplyCapture() unexpected error = %v", err)
		}
		version := p.Version
		err := p.BeginCapture("att_cap_2", p.Amount, testNow)
		if !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("second BeginCapture() error = %v, want %v", err, ErrInvalidTransition)
		}
		if p.Status != PaymentCaptured || p.Version != version {
			t.Fatalf("payment changed after second capture: status=%s version=%d", p.Status, p.Version)
		}
	})

	t.Run("apply capture with wrong attempt or pending operation", func(t *testing.T) {
		p := authorizedTestPayment(t)
		if err := p.BeginCapture("att_cap", p.Amount, testNow); err != nil {
			t.Fatalf("BeginCapture() unexpected error = %v", err)
		}
		result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cap"}
		if err := p.ApplyCapture("att_other", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ApplyCapture() with wrong attempt error = %v, want %v", err, ErrInvalidTransition)
		}
		if err := p.ApplyAuthorization("att_cap", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ApplyAuthorization() during capture error = %v, want %v", err, ErrInvalidTransition)
		}
		if p.Status != PaymentProcessing || p.PendingOperation != OperationCapture {
			t.Fatalf("payment changed after rejected apply: status=%s pending=%s", p.Status, p.PendingOperation)
		}
	})

	t.Run("apply capture on non PROCESSING payment", func(t *testing.T) {
		p := authorizedTestPayment(t)
		result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cap"}
		if err := p.ApplyCapture("att_cap", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ApplyCapture() error = %v, want %v", err, ErrInvalidTransition)
		}
	})
}

func TestCaptureOutcomes(t *testing.T) {
	t.Run("definitive failure returns to AUTHORIZED", func(t *testing.T) {
		p := authorizedTestPayment(t)
		if err := p.BeginCapture("att_cap", p.Amount, testNow); err != nil {
			t.Fatalf("BeginCapture() unexpected error = %v", err)
		}
		result := AttemptResult{Status: AttemptFailed, FailureClass: FailureDeclined}
		if err := p.ApplyCapture("att_cap", result, testNow); err != nil {
			t.Fatalf("ApplyCapture() unexpected error = %v", err)
		}
		if p.Status != PaymentAuthorized || p.CapturedAmount.MinorUnits != 0 {
			t.Fatalf("status/captured = %s/%d, want AUTHORIZED/0", p.Status, p.CapturedAmount.MinorUnits)
		}
		if p.PendingOperation != "" || p.PendingAttemptID != "" {
			t.Fatalf("pending operation not cleared: %s/%s", p.PendingOperation, p.PendingAttemptID)
		}
	})

	t.Run("unknown outcome moves to UNKNOWN and blocks operations", func(t *testing.T) {
		p := authorizedTestPayment(t)
		if err := p.BeginCapture("att_cap", p.Amount, testNow); err != nil {
			t.Fatalf("BeginCapture() unexpected error = %v", err)
		}
		result := AttemptResult{Status: AttemptUnknown, FailureClass: FailureUnknownOutcome}
		if err := p.ApplyCapture("att_cap", result, testNow); err != nil {
			t.Fatalf("ApplyCapture() unexpected error = %v", err)
		}
		if p.Status != PaymentUnknown {
			t.Fatalf("status = %s, want UNKNOWN", p.Status)
		}
		if p.CapturedAmount.MinorUnits != 0 {
			t.Fatalf("captured amount = %d, want 0", p.CapturedAmount.MinorUnits)
		}
		if err := p.BeginCapture("att_cap_2", p.Amount, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("capture on UNKNOWN error = %v, want %v", err, ErrInvalidTransition)
		}
		if err := p.BeginCancel("att_cancel", testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("cancel on UNKNOWN error = %v, want %v", err, ErrInvalidTransition)
		}
		if err := p.BeginAuthorization("att_auth_2", testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("authorize on UNKNOWN error = %v, want %v", err, ErrInvalidTransition)
		}
		if err := p.CancelBeforeAuthorization(testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("cancel-before-authorization on UNKNOWN error = %v, want %v", err, ErrInvalidTransition)
		}
	})
}

func TestCancelBeforeAuthorization(t *testing.T) {
	p := newTestPayment(t)
	if err := p.CancelBeforeAuthorization(testNow.Add(time.Second)); err != nil {
		t.Fatalf("CancelBeforeAuthorization() unexpected error = %v", err)
	}
	if p.Status != PaymentCanceled || p.Version != 2 {
		t.Fatalf("status/version = %s/%d, want CANCELED/2", p.Status, p.Version)
	}
	if err := p.BeginAuthorization("att_auth", testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("authorize on CANCELED error = %v, want %v", err, ErrInvalidTransition)
	}
	if err := p.BeginCapture("att_cap", p.Amount, testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("capture on CANCELED error = %v, want %v", err, ErrInvalidTransition)
	}
	if err := p.CancelBeforeAuthorization(testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second cancel-before-authorization error = %v, want %v", err, ErrInvalidTransition)
	}
}

func TestCancelBeforeAuthorizationRejectsOtherStatuses(t *testing.T) {
	for _, status := range []PaymentStatus{
		PaymentProcessing, PaymentAuthorized, PaymentCaptured, PaymentFailed,
		PaymentCanceled, PaymentUnknown, PaymentPartiallyRefunded, PaymentRefunded,
	} {
		p := newTestPayment(t)
		p.Status = status
		if err := p.CancelBeforeAuthorization(testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("status %s: error = %v, want %v", status, err, ErrInvalidTransition)
		}
	}
}

func TestCancelAuthorizedOutcomes(t *testing.T) {
	tests := []struct {
		name       string
		result     AttemptResult
		wantStatus PaymentStatus
	}{
		{
			name:       "success",
			result:     AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cancel"},
			wantStatus: PaymentCanceled,
		},
		{
			name:       "definitive failure returns to AUTHORIZED",
			result:     AttemptResult{Status: AttemptFailed, FailureClass: FailureDeclined},
			wantStatus: PaymentAuthorized,
		},
		{
			name:       "unknown outcome",
			result:     AttemptResult{Status: AttemptUnknown, FailureClass: FailureUnknownOutcome},
			wantStatus: PaymentUnknown,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := authorizedTestPayment(t)
			if err := p.BeginCancel("att_cancel", testNow); err != nil {
				t.Fatalf("BeginCancel() unexpected error = %v", err)
			}
			if p.Status != PaymentProcessing || p.PendingOperation != OperationCancel || p.PendingAttemptID != "att_cancel" {
				t.Fatalf("after BeginCancel status/pending = %s/%s/%s", p.Status, p.PendingOperation, p.PendingAttemptID)
			}
			if err := p.ApplyCancel("att_cancel", tt.result, testNow); err != nil {
				t.Fatalf("ApplyCancel() unexpected error = %v", err)
			}
			if p.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s", p.Status, tt.wantStatus)
			}
			if p.PendingOperation != "" || p.PendingAttemptID != "" {
				t.Fatalf("pending operation not cleared: %s/%s", p.PendingOperation, p.PendingAttemptID)
			}
		})
	}
}

func TestCancelRejectsInvalidTransitions(t *testing.T) {
	t.Run("begin cancel on non AUTHORIZED payment", func(t *testing.T) {
		for _, status := range []PaymentStatus{
			PaymentCreated, PaymentProcessing, PaymentCaptured, PaymentFailed,
			PaymentCanceled, PaymentUnknown, PaymentPartiallyRefunded, PaymentRefunded,
		} {
			p := authorizedTestPayment(t)
			p.Status = status
			if err := p.BeginCancel("att_cancel", testNow); !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("status %s: error = %v, want %v", status, err, ErrInvalidTransition)
			}
		}
	})

	t.Run("apply cancel with wrong attempt or pending operation", func(t *testing.T) {
		p := authorizedTestPayment(t)
		if err := p.BeginCancel("att_cancel", testNow); err != nil {
			t.Fatalf("BeginCancel() unexpected error = %v", err)
		}
		result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cancel"}
		if err := p.ApplyCancel("att_other", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ApplyCancel() with wrong attempt error = %v, want %v", err, ErrInvalidTransition)
		}
		if err := p.ApplyCapture("att_cancel", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ApplyCapture() during cancel error = %v, want %v", err, ErrInvalidTransition)
		}
	})

	t.Run("apply cancel on non PROCESSING payment", func(t *testing.T) {
		p := authorizedTestPayment(t)
		result := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cancel"}
		if err := p.ApplyCancel("att_cancel", result, testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("ApplyCancel() error = %v, want %v", err, ErrInvalidTransition)
		}
	})

	t.Run("capture and cancel after CAPTURED", func(t *testing.T) {
		p := authorizedTestPayment(t)
		if err := p.BeginCapture("att_cap", p.Amount, testNow); err != nil {
			t.Fatalf("BeginCapture() unexpected error = %v", err)
		}
		if err := p.ApplyCapture("att_cap", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_cap"}, testNow); err != nil {
			t.Fatalf("ApplyCapture() unexpected error = %v", err)
		}
		if err := p.BeginCancel("att_cancel", testNow); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("cancel after capture error = %v, want %v", err, ErrInvalidTransition)
		}
	})
}
