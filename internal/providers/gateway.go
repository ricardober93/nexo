// Package providers defines the port between payment orchestration and
// external payment providers. Adapters live under internal/providers/adapters.
package providers

import (
	"context"
	"fmt"
)

// Operation result statuses returned by a provider.
const (
	StatusSucceeded = "SUCCEEDED"
	StatusFailed    = "FAILED"
	StatusUnknown   = "UNKNOWN"
	// StatusNotFound is the answer to a status query when the provider has no
	// record of the idempotency key, meaning no external effect happened.
	StatusNotFound = "NOT_FOUND"
)

// Operation names shared by providers and simulators.
const (
	OperationAuthorize = "AUTHORIZE"
	OperationCapture   = "CAPTURE"
	OperationCancel    = "CANCEL"
	OperationRefund    = "REFUND"
)

// Failure classes that explain why an operation did not succeed.
const (
	FailureDeclined       = "DECLINED"
	FailureRejected       = "REJECTED"
	FailureUnavailable    = "UNAVAILABLE"
	FailureUnknownOutcome = "UNKNOWN_OUTCOME"
)

// ErrorClass tells the caller whether an external effect may have happened.
type ErrorClass string

const (
	// ErrorClassNoEffect means the provider did not process the operation and
	// it is safe to retry or fail over.
	ErrorClassNoEffect ErrorClass = "NO_EFFECT"
	// ErrorClassDefinitiveFailure means the provider rejected the operation
	// without external effect.
	ErrorClassDefinitiveFailure ErrorClass = "DEFINITIVE_FAILURE"
	// ErrorClassUnknownOutcome means the operation may have been processed;
	// it must not be retried blindly.
	ErrorClassUnknownOutcome ErrorClass = "UNKNOWN_OUTCOME"
)

// Error is a classified provider failure.
type Error struct {
	Class   ErrorClass
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("provider error (%s): %s", e.Class, e.Message)
	}
	return fmt.Sprintf("provider error (%s/%s): %s", e.Class, e.Code, e.Message)
}

// Gateway is the outgoing port for provider operations. It grows with the
// capabilities needed by each change.
type Gateway interface {
	Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error)
	Capture(ctx context.Context, req CaptureRequest) (OperationResult, error)
	Cancel(ctx context.Context, req CancelRequest) (OperationResult, error)
	Refund(ctx context.Context, req RefundRequest) (OperationResult, error)
	GetStatus(ctx context.Context, req StatusRequest) (OperationResult, error)
	Capabilities(ctx context.Context) (Capabilities, error)
}

// Capabilities describes what a provider supports and its configured cost.
type Capabilities struct {
	ProviderID     string   `json:"provider_id"`
	Currencies     []string `json:"currencies"`
	Operations     []string `json:"operations"`
	MinAmountMinor int64    `json:"min_amount_minor"`
	MaxAmountMinor int64    `json:"max_amount_minor"`
	// CostFixedMinor and CostBps are the provider's configured cost used by
	// the COST routing strategy. CostBps is expressed in basis points.
	CostFixedMinor int64 `json:"cost_fixed_minor"`
	CostBps        int64 `json:"cost_bps"`
}

// StatusRequest asks a provider for the outcome of an operation identified by
// the same idempotency key used for the original call.
type StatusRequest struct {
	ProviderID     string
	IdempotencyKey string
}

// Amount is an integer amount in minor units of an ISO 4217 currency.
type Amount struct {
	MinorUnits int64
	Currency   string
}

// AuthorizeRequest asks a provider to authorize a payment.
type AuthorizeRequest struct {
	ProviderID     string
	IdempotencyKey string
	PaymentID      string
	Reference      string
	Amount         Amount
}

// CaptureRequest asks a provider to capture a previously authorized payment.
type CaptureRequest struct {
	ProviderID     string
	IdempotencyKey string
	PaymentID      string
	Amount         Amount
}

// CancelRequest asks a provider to cancel a previously authorized payment.
type CancelRequest struct {
	ProviderID     string
	IdempotencyKey string
	PaymentID      string
}

// RefundRequest asks a provider to refund a previously captured payment.
type RefundRequest struct {
	ProviderID     string
	IdempotencyKey string
	PaymentID      string
	RefundID       string
	Amount         Amount
}

// OperationResult is the provider's answer to an operation.
type OperationResult struct {
	Status            string
	ProviderReference string
	FailureClass      string
}
