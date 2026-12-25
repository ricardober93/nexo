package domain

// PaymentStatus is the lifecycle state of a payment.
type PaymentStatus string

const (
	PaymentCreated           PaymentStatus = "CREATED"
	PaymentProcessing        PaymentStatus = "PROCESSING"
	PaymentAuthorized        PaymentStatus = "AUTHORIZED"
	PaymentCaptured          PaymentStatus = "CAPTURED"
	PaymentFailed            PaymentStatus = "FAILED"
	PaymentCanceled          PaymentStatus = "CANCELED"
	PaymentUnknown           PaymentStatus = "UNKNOWN"
	PaymentPartiallyRefunded PaymentStatus = "PARTIALLY_REFUNDED"
	PaymentRefunded          PaymentStatus = "REFUNDED"
)

// IsValid reports whether the status is a known payment status.
func (s PaymentStatus) IsValid() bool {
	switch s {
	case PaymentCreated, PaymentProcessing, PaymentAuthorized, PaymentCaptured,
		PaymentFailed, PaymentCanceled, PaymentUnknown, PaymentPartiallyRefunded, PaymentRefunded:
		return true
	default:
		return false
	}
}

// AttemptOperation is the external operation an attempt performs.
type AttemptOperation string

const (
	OperationAuthorize AttemptOperation = "AUTHORIZE"
	OperationCapture   AttemptOperation = "CAPTURE"
	OperationCancel    AttemptOperation = "CANCEL"
)

// IsValid reports whether the operation is known.
func (o AttemptOperation) IsValid() bool {
	switch o {
	case OperationAuthorize, OperationCapture, OperationCancel:
		return true
	default:
		return false
	}
}

// AttemptStatus is the state of a single provider attempt.
type AttemptStatus string

const (
	AttemptPending   AttemptStatus = "PENDING"
	AttemptSucceeded AttemptStatus = "SUCCEEDED"
	AttemptFailed    AttemptStatus = "FAILED"
	AttemptUnknown   AttemptStatus = "UNKNOWN"
)

// IsValid reports whether the attempt status is known.
func (s AttemptStatus) IsValid() bool {
	switch s {
	case AttemptPending, AttemptSucceeded, AttemptFailed, AttemptUnknown:
		return true
	default:
		return false
	}
}

// FailureClass classifies why an attempt did not succeed.
type FailureClass string

const (
	FailureDeclined       FailureClass = "DECLINED"
	FailureRejected       FailureClass = "REJECTED"
	FailureUnavailable    FailureClass = "UNAVAILABLE"
	FailureUnknownOutcome FailureClass = "UNKNOWN_OUTCOME"
)

// IsValid reports whether the failure class is known.
func (c FailureClass) IsValid() bool {
	switch c {
	case FailureDeclined, FailureRejected, FailureUnavailable, FailureUnknownOutcome:
		return true
	default:
		return false
	}
}
