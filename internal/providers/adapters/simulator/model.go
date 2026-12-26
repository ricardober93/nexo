package simulator

import (
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

// Operation is one provider operation simulated by the gateway.
type Operation string

const (
	OperationAuthorize Operation = Operation(providers.OperationAuthorize)
	OperationCapture   Operation = Operation(providers.OperationCapture)
	OperationCancel    Operation = Operation(providers.OperationCancel)
	OperationRefund    Operation = Operation(providers.OperationRefund)
)

// IsValid reports whether the operation is known.
func (o Operation) IsValid() bool {
	switch o {
	case OperationAuthorize, OperationCapture, OperationCancel, OperationRefund:
		return true
	default:
		return false
	}
}

// FaultMode is the configurable failure or delay injected into an operation.
type FaultMode string

const (
	FaultDecline      FaultMode = "DECLINE"
	FaultUnavailable  FaultMode = "UNAVAILABLE"
	FaultDropResponse FaultMode = "DROP_RESPONSE"
	FaultLatency      FaultMode = "LATENCY"
)

// IsValid reports whether the fault mode is known.
func (m FaultMode) IsValid() bool {
	switch m {
	case FaultDecline, FaultUnavailable, FaultDropResponse, FaultLatency:
		return true
	default:
		return false
	}
}

// ProviderConfig is the identity and configuration of one simulated provider.
type ProviderConfig struct {
	ID              string
	Currencies      []string
	Operations      []Operation
	MinAmountMinor  int64
	MaxAmountMinor  int64
	CostFixedMinor  int64
	CostBps         int64
	ReferencePrefix string
	DefaultLatency  time.Duration
}

func (p ProviderConfig) supports(op Operation) bool {
	for _, supported := range p.Operations {
		if supported == op {
			return true
		}
	}
	return false
}

func (p ProviderConfig) supportsCurrency(currency string) bool {
	for _, supported := range p.Currencies {
		if supported == currency {
			return true
		}
	}
	return false
}

// OperationRecord is one persisted provider operation.
type OperationRecord struct {
	ProviderID        string
	IdempotencyKey    string
	Operation         Operation
	RequestHash       [32]byte
	Amount            providers.Amount
	Status            string
	ProviderReference string
	FailureClass      string
	PaymentID         string
	RefundID          string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Fault is a configured fault for a provider operation. Remaining 0 means the
// fault stays active until cleared; a positive value is consumed per call.
type Fault struct {
	ProviderID string
	Operation  Operation
	Mode       FaultMode
	Remaining  int
	LatencyMS  int
}

// StatementLine is one processed operation in a provider statement.
type StatementLine struct {
	ProviderReference string
	IdempotencyKey    string
	Operation         Operation
	Status            string
	AmountMinor       int64
	Currency          string
	OccurredAt        time.Time
}

// Request is an operation request sent to a simulated provider.
type Request struct {
	ProviderID     string
	IdempotencyKey string
	Operation      Operation
	PaymentID      string
	Reference      string
	RefundID       string
	Amount         providers.Amount
}

// Execution is the outcome of an operation, including the signal to drop the
// HTTP response after processing.
type Execution struct {
	Record       OperationRecord
	DropResponse bool
}

var (
	ErrUnknownProvider      = errors.New("unknown provider")
	ErrUnknownOperation     = errors.New("unknown operation")
	ErrUnsupportedOperation = errors.New("operation not supported by provider")
	ErrInvalidRequest       = errors.New("invalid request")
	ErrInvalidFault         = errors.New("invalid fault configuration")
	ErrIdempotencyConflict  = errors.New("idempotency key reused with a different payload")
	ErrOperationNotFound    = errors.New("operation not found")
	ErrUnavailable          = errors.New("provider unavailable")
)
