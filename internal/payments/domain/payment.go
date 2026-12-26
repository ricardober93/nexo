package domain

import (
	"fmt"
	"time"
)

// PaymentIntent is the aggregate root of a payment.
type PaymentIntent struct {
	ID                     string
	TenantID               string
	MerchantID             string
	Reference              string
	Amount                 Money
	Status                 PaymentStatus
	CapturedAmount         Money
	RefundedAmount         Money
	RefundedReservedAmount Money
	PendingOperation       AttemptOperation
	PendingAttemptID       string
	Version                int64
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// NewPaymentIntent creates a payment in CREATED status with optimistic
// version 1 and UTC timestamps.
func NewPaymentIntent(id, tenantID, merchantID, reference string, amount Money, now time.Time) (PaymentIntent, error) {
	if id == "" || tenantID == "" || merchantID == "" {
		return PaymentIntent{}, fmt.Errorf("%w: id, tenant and merchant are required", ErrInvalidArgument)
	}
	if err := amount.validate(); err != nil {
		return PaymentIntent{}, err
	}
	if amount.MinorUnits <= 0 {
		return PaymentIntent{}, fmt.Errorf("%w: payment amount must be positive", ErrInvalidAmount)
	}
	zero, err := ZeroMoney(amount.Currency)
	if err != nil {
		return PaymentIntent{}, err
	}
	ts := now.UTC()
	return PaymentIntent{
		ID:                     id,
		TenantID:               tenantID,
		MerchantID:             merchantID,
		Reference:              reference,
		Amount:                 amount,
		Status:                 PaymentCreated,
		CapturedAmount:         zero,
		RefundedAmount:         zero,
		RefundedReservedAmount: zero,
		Version:                1,
		CreatedAt:              ts,
		UpdatedAt:              ts,
	}, nil
}

// BeginAuthorization moves a CREATED payment to PROCESSING before the external
// call is made.
func (p *PaymentIntent) BeginAuthorization(attemptID string, now time.Time) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentCreated {
		return fmt.Errorf("%w: cannot authorize a payment in status %s", ErrInvalidTransition, p.Status)
	}
	p.beginOperation(OperationAuthorize, attemptID, now)
	return nil
}

// SwitchPendingAttempt moves an in-flight PROCESSING operation to a new attempt
// after a confirmed no-effect failure, keeping the payment PROCESSING.
func (p *PaymentIntent) SwitchPendingAttempt(operation AttemptOperation, attemptID string, now time.Time) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentProcessing {
		return fmt.Errorf("%w: cannot switch attempt for a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if p.PendingOperation != operation {
		return fmt.Errorf("%w: pending operation is %s, not %s", ErrInvalidTransition, p.PendingOperation, operation)
	}
	if p.PendingAttemptID == attemptID {
		return fmt.Errorf("%w: attempt %s is already pending", ErrInvalidArgument, attemptID)
	}
	p.PendingAttemptID = attemptID
	p.touch(now)
	return nil
}

// ApplyAuthorization applies the outcome of an authorization attempt to a
// PROCESSING payment.
func (p *PaymentIntent) ApplyAuthorization(attemptID string, result AttemptResult, now time.Time) error {
	if err := p.ensurePending(OperationAuthorize, attemptID); err != nil {
		return err
	}
	if err := result.Validate(); err != nil {
		return err
	}
	switch result.Status {
	case AttemptSucceeded:
		p.Status = PaymentAuthorized
	case AttemptFailed:
		p.Status = PaymentFailed
	case AttemptUnknown:
		p.Status = PaymentUnknown
	default:
		return fmt.Errorf("%w: unknown attempt status %q", ErrInvalidAttemptResult, result.Status)
	}
	p.clearOperation(now)
	return nil
}

// BeginCapture starts the single full capture of an AUTHORIZED payment.
func (p *PaymentIntent) BeginCapture(attemptID string, amount Money, now time.Time) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentAuthorized {
		return fmt.Errorf("%w: cannot capture a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if err := amount.validate(); err != nil {
		return err
	}
	if amount.Currency != p.Amount.Currency {
		return fmt.Errorf("%w: capture currency %s does not match payment currency %s", ErrCurrencyMismatch, amount.Currency, p.Amount.Currency)
	}
	if amount.MinorUnits != p.Amount.MinorUnits {
		return fmt.Errorf("%w: capture must be for the full authorized amount of %d, got %d", ErrInvalidAmount, p.Amount.MinorUnits, amount.MinorUnits)
	}
	p.beginOperation(OperationCapture, attemptID, now)
	return nil
}

// ApplyCapture applies the outcome of a capture attempt. A definitive failure
// returns the payment to AUTHORIZED; an unknown outcome moves it to UNKNOWN.
func (p *PaymentIntent) ApplyCapture(attemptID string, result AttemptResult, now time.Time) error {
	if err := p.ensurePending(OperationCapture, attemptID); err != nil {
		return err
	}
	if err := result.Validate(); err != nil {
		return err
	}
	switch result.Status {
	case AttemptSucceeded:
		p.CapturedAmount = p.Amount
		p.Status = PaymentCaptured
	case AttemptFailed:
		p.Status = PaymentAuthorized
	case AttemptUnknown:
		p.Status = PaymentUnknown
	default:
		return fmt.Errorf("%w: unknown attempt status %q", ErrInvalidAttemptResult, result.Status)
	}
	p.clearOperation(now)
	return nil
}

// ApplyEvidence applies a definitive provider outcome to a payment in UNKNOWN
// status using the operation that was in flight when the outcome became
// uncertain. The payment and attempt transitions remain idempotent at the
// application layer.
func (p *PaymentIntent) ApplyEvidence(operation AttemptOperation, result AttemptResult, now time.Time) error {
	if p.Status != PaymentUnknown {
		return fmt.Errorf("%w: cannot apply evidence to a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if err := result.Validate(); err != nil {
		return err
	}
	if result.Status == AttemptUnknown {
		return fmt.Errorf("%w: evidence requires a definitive result", ErrInvalidAttemptResult)
	}
	switch operation {
	case OperationAuthorize:
		if result.Status == AttemptSucceeded {
			p.Status = PaymentAuthorized
		} else {
			p.Status = PaymentFailed
		}
	case OperationCapture:
		if result.Status == AttemptSucceeded {
			p.CapturedAmount = p.Amount
			p.Status = PaymentCaptured
		} else {
			p.Status = PaymentAuthorized
		}
	case OperationCancel:
		if result.Status == AttemptSucceeded {
			p.Status = PaymentCanceled
		} else {
			p.Status = PaymentAuthorized
		}
	default:
		return fmt.Errorf("%w: unsupported evidence operation %q", ErrInvalidArgument, operation)
	}
	p.clearOperation(now)
	return nil
}

// CancelBeforeAuthorization cancels a payment that has not been sent to a
// provider, without creating an external attempt.
func (p *PaymentIntent) CancelBeforeAuthorization(now time.Time) error {
	if p.Status != PaymentCreated {
		return fmt.Errorf("%w: cannot cancel without a provider call in status %s", ErrInvalidTransition, p.Status)
	}
	p.Status = PaymentCanceled
	p.touch(now)
	return nil
}

// BeginCancel starts the cancellation of an AUTHORIZED payment.
func (p *PaymentIntent) BeginCancel(attemptID string, now time.Time) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentAuthorized {
		return fmt.Errorf("%w: cannot cancel a payment in status %s", ErrInvalidTransition, p.Status)
	}
	p.beginOperation(OperationCancel, attemptID, now)
	return nil
}

// ApplyCancel applies the outcome of a cancellation attempt. A definitive
// failure returns the payment to AUTHORIZED; an unknown outcome moves it to UNKNOWN.
func (p *PaymentIntent) ApplyCancel(attemptID string, result AttemptResult, now time.Time) error {
	if err := p.ensurePending(OperationCancel, attemptID); err != nil {
		return err
	}
	if err := result.Validate(); err != nil {
		return err
	}
	switch result.Status {
	case AttemptSucceeded:
		p.Status = PaymentCanceled
	case AttemptFailed:
		p.Status = PaymentAuthorized
	case AttemptUnknown:
		p.Status = PaymentUnknown
	default:
		return fmt.Errorf("%w: unknown attempt status %q", ErrInvalidAttemptResult, result.Status)
	}
	p.clearOperation(now)
	return nil
}

// ApplyRefundSettled applies a settled refund to a captured payment. The
// refund flow that drives it arrives in the refunds-and-compensation change.
func (p *PaymentIntent) ApplyRefundSettled(amount Money, now time.Time) error {
	if p.Status != PaymentCaptured && p.Status != PaymentPartiallyRefunded {
		return fmt.Errorf("%w: cannot refund a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if err := amount.validate(); err != nil {
		return err
	}
	if amount.MinorUnits <= 0 {
		return fmt.Errorf("%w: refund amount must be positive", ErrInvalidAmount)
	}
	if amount.Currency != p.CapturedAmount.Currency {
		return fmt.Errorf("%w: refund currency %s does not match captured currency %s", ErrCurrencyMismatch, amount.Currency, p.CapturedAmount.Currency)
	}
	refunded, err := p.RefundedAmount.Add(amount)
	if err != nil {
		return err
	}
	if refunded.MinorUnits > p.CapturedAmount.MinorUnits {
		return fmt.Errorf("%w: refund of %d exceeds remaining captured amount %d", ErrInsufficientAmount, amount.MinorUnits, p.CapturedAmount.MinorUnits-p.RefundedAmount.MinorUnits)
	}
	p.RefundedAmount = refunded
	if p.RefundedAmount.MinorUnits == p.CapturedAmount.MinorUnits {
		p.Status = PaymentRefunded
	} else {
		p.Status = PaymentPartiallyRefunded
	}
	p.touch(now)
	return nil
}

// ReserveRefund atomically reserves part of the captured amount for a refund
// without changing the payment status; the status only reflects settled
// refunds.
func (p *PaymentIntent) ReserveRefund(refundID string, amount Money, now time.Time) error {
	if refundID == "" {
		return fmt.Errorf("%w: refund id is required", ErrInvalidArgument)
	}
	if err := p.validateRefundAmount(amount); err != nil {
		return err
	}
	if p.Status != PaymentCaptured && p.Status != PaymentPartiallyRefunded {
		return fmt.Errorf("%w: cannot reserve a refund on a payment in status %s", ErrInvalidTransition, p.Status)
	}
	total, err := p.RefundedAmount.Add(p.RefundedReservedAmount)
	if err != nil {
		return err
	}
	total, err = total.Add(amount)
	if err != nil {
		return err
	}
	if total.MinorUnits > p.CapturedAmount.MinorUnits {
		available := p.CapturedAmount.MinorUnits - p.RefundedAmount.MinorUnits - p.RefundedReservedAmount.MinorUnits
		return fmt.Errorf("%w: refund of %d exceeds available captured amount %d", ErrInsufficientAmount, amount.MinorUnits, available)
	}
	reserved, err := p.RefundedReservedAmount.Add(amount)
	if err != nil {
		return err
	}
	p.RefundedReservedAmount = reserved
	p.touch(now)
	return nil
}

// SettleRefund converts a reserved refund into a settled refund and derives
// the payment status from the settled total (PARTIALLY_REFUNDED or REFUNDED).
func (p *PaymentIntent) SettleRefund(refundID string, amount Money, now time.Time) error {
	if refundID == "" {
		return fmt.Errorf("%w: refund id is required", ErrInvalidArgument)
	}
	if err := p.validateRefundAmount(amount); err != nil {
		return err
	}
	if p.Status != PaymentCaptured && p.Status != PaymentPartiallyRefunded {
		return fmt.Errorf("%w: cannot settle a refund on a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if amount.MinorUnits > p.RefundedReservedAmount.MinorUnits {
		return fmt.Errorf("%w: refund of %d exceeds reserved amount %d", ErrInsufficientAmount, amount.MinorUnits, p.RefundedReservedAmount.MinorUnits)
	}
	reserved, err := p.RefundedReservedAmount.Sub(amount)
	if err != nil {
		return err
	}
	refunded, err := p.RefundedAmount.Add(amount)
	if err != nil {
		return err
	}
	if refunded.MinorUnits > p.CapturedAmount.MinorUnits {
		return fmt.Errorf("%w: refund of %d exceeds captured amount %d", ErrInsufficientAmount, amount.MinorUnits, p.CapturedAmount.MinorUnits)
	}
	p.RefundedReservedAmount = reserved
	p.RefundedAmount = refunded
	if p.RefundedAmount.MinorUnits == p.CapturedAmount.MinorUnits {
		p.Status = PaymentRefunded
	} else {
		p.Status = PaymentPartiallyRefunded
	}
	p.touch(now)
	return nil
}

// ReleaseRefund releases a reserved refund that had no external effect,
// making the amount available again without changing the payment status.
func (p *PaymentIntent) ReleaseRefund(refundID string, amount Money, now time.Time) error {
	if refundID == "" {
		return fmt.Errorf("%w: refund id is required", ErrInvalidArgument)
	}
	if err := p.validateRefundAmount(amount); err != nil {
		return err
	}
	if p.Status != PaymentCaptured && p.Status != PaymentPartiallyRefunded {
		return fmt.Errorf("%w: cannot release a refund on a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if amount.MinorUnits > p.RefundedReservedAmount.MinorUnits {
		return fmt.Errorf("%w: release of %d exceeds reserved amount %d", ErrInsufficientAmount, amount.MinorUnits, p.RefundedReservedAmount.MinorUnits)
	}
	reserved, err := p.RefundedReservedAmount.Sub(amount)
	if err != nil {
		return err
	}
	p.RefundedReservedAmount = reserved
	p.touch(now)
	return nil
}

func (p *PaymentIntent) validateRefundAmount(amount Money) error {
	if err := amount.validate(); err != nil {
		return err
	}
	if amount.MinorUnits <= 0 {
		return fmt.Errorf("%w: refund amount must be positive", ErrInvalidAmount)
	}
	if p.CapturedAmount.Currency == "" || amount.Currency != p.CapturedAmount.Currency {
		return fmt.Errorf("%w: refund currency %s does not match captured currency %s", ErrCurrencyMismatch, amount.Currency, p.CapturedAmount.Currency)
	}
	return nil
}

func (p *PaymentIntent) beginOperation(operation AttemptOperation, attemptID string, now time.Time) {
	p.Status = PaymentProcessing
	p.PendingOperation = operation
	p.PendingAttemptID = attemptID
	p.touch(now)
}

func (p *PaymentIntent) ensurePending(operation AttemptOperation, attemptID string) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentProcessing {
		return fmt.Errorf("%w: payment is not processing an operation (status %s)", ErrInvalidTransition, p.Status)
	}
	if p.PendingOperation != operation || p.PendingAttemptID != attemptID {
		return fmt.Errorf("%w: pending operation is %s/%s, not %s/%s", ErrInvalidTransition, p.PendingOperation, p.PendingAttemptID, operation, attemptID)
	}
	return nil
}

func (p *PaymentIntent) clearOperation(now time.Time) {
	p.PendingOperation = ""
	p.PendingAttemptID = ""
	p.touch(now)
}

func (p *PaymentIntent) touch(now time.Time) {
	p.Version++
	p.UpdatedAt = now.UTC()
}
