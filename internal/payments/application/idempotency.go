package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

// Idempotency operation names. Keys are scoped by tenant, operation and key.
const (
	OperationCreatePayment    = "payment.create"
	OperationAuthorizePayment = "payment.authorize"
	OperationRefundPayment    = "refund"
)

const (
	maxIdempotencyKeyLength       = 255
	defaultIdempotencyWaitTimeout = 5 * time.Second
	defaultIdempotencyRecordTTL   = 24 * time.Hour
	defaultIdempotencyLease       = 60 * time.Second
)

// Idempotency port errors.
var (
	ErrIdempotencyKeyRequired    = errors.New("idempotency key is required")
	ErrInvalidIdempotencyKey     = errors.New("invalid idempotency key")
	ErrIdempotencyConflict       = errors.New("idempotency key reused with a different payload")
	ErrIdempotencyRecordNotFound = errors.New("idempotency record not found")
)

// IdempotencyState is the lifecycle state of an idempotency record.
type IdempotencyState string

const (
	IdempotencyInProgress IdempotencyState = "IN_PROGRESS"
	IdempotencyCompleted  IdempotencyState = "COMPLETED"
)

// IdempotencyRecord persists the canonical payload hash and the stored
// response of one idempotent operation.
type IdempotencyRecord struct {
	TenantID            string
	Operation           string
	Key                 string
	RequestHash         [32]byte
	State               IdempotencyState
	ResponseStatus      int
	ResponseContentType string
	ResponseBody        []byte
	ResourceID          string
	CreatedAt           time.Time
	CompletedAt         *time.Time
	ExpiresAt           time.Time
	OwnerID             string
	LeaseExpiresAt      *time.Time
	Attempts            int
}

// StoredResponse is the response snapshot replayed for duplicate requests.
type StoredResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

// IdempotencyStore persists idempotency records in PostgreSQL.
type IdempotencyStore interface {
	Reserve(ctx context.Context, rec IdempotencyRecord) (existing IdempotencyRecord, created bool, err error)
	Complete(ctx context.Context, tenantID, operation, key string, resp StoredResponse) error
	Get(ctx context.Context, tenantID, operation, key string) (IdempotencyRecord, error)
	WaitForCompletion(ctx context.Context, tenantID, operation, key string, until time.Time) (IdempotencyRecord, error)
	// ClaimExpired atomically leases up to limit IN_PROGRESS records whose
	// lease expired (or was never set), increments their attempts and returns
	// them owned by ownerID until leaseExpiresAt.
	ClaimExpired(ctx context.Context, now time.Time, ownerID string, leaseExpiresAt time.Time, limit int) ([]IdempotencyRecord, error)
	// ClaimUnknown atomically leases up to limit COMPLETED authorization
	// records whose payment is UNKNOWN, reusing the lease columns so two
	// workers do not resolve the same payment concurrently.
	ClaimUnknown(ctx context.Context, now time.Time, ownerID string, leaseExpiresAt time.Time, limit int) ([]IdempotencyRecord, error)
	// Release renews the lease of a record only when it is still owned by
	// ownerID, so a worker never overwrites a lease claimed by another one.
	Release(ctx context.Context, tenantID, operation, key, ownerID string, leaseExpiresAt time.Time) error
	CountInProgress(ctx context.Context) (int64, error)
}

// PaymentPresenter renders a payment into the response snapshot stored for
// idempotent replays. The HTTP adapter implements this port.
type PaymentPresenter interface {
	Created(payment domain.PaymentIntent) (StoredResponse, error)
	Authorized(payment domain.PaymentIntent) (StoredResponse, error)
	RiskDenied(payment domain.PaymentIntent, risk RiskAssessment) (StoredResponse, error)
	RiskHeld(payment domain.PaymentIntent, risk RiskAssessment) (StoredResponse, error)
	Refunded(refund domain.Refund) (StoredResponse, error)
}

// PaymentResult is the outcome of an idempotent payment operation.
type PaymentResult struct {
	Payment    domain.PaymentIntent
	Replay     *StoredResponse
	InProgress bool
	ResourceID string
}

type moneyPayload struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type createPaymentPayload struct {
	MerchantID string       `json:"merchant_id"`
	Amount     moneyPayload `json:"amount"`
	Reference  string       `json:"reference"`
}

type authorizePayload struct {
	PaymentID string `json:"payment_id"`
}

type refundPayload struct {
	PaymentID string       `json:"payment_id"`
	Amount    moneyPayload `json:"amount"`
	Reason    string       `json:"reason"`
}

// canonicalMoneyPayload orders fields lexicographically by JSON key so the
// common payment payloads can be hashed without a generic decode/encode pass.
type canonicalMoneyPayload struct {
	Currency   string `json:"currency"`
	MinorUnits int64  `json:"minor_units"`
}

type canonicalCreatePaymentPayload struct {
	Amount     canonicalMoneyPayload `json:"amount"`
	MerchantID string                `json:"merchant_id"`
	Reference  string                `json:"reference"`
}

type canonicalRefundPayload struct {
	Amount    canonicalMoneyPayload `json:"amount"`
	PaymentID string                `json:"payment_id"`
	Reason    string                `json:"reason"`
}

// CanonicalPayloadHash returns the SHA-256 of the canonical JSON encoding of v:
// object keys sorted lexicographically, no insignificant whitespace and numbers
// preserved exactly.
func CanonicalPayloadHash(v any) ([32]byte, error) {
	switch payload := v.(type) {
	case createPaymentPayload:
		canonical, err := json.Marshal(canonicalCreatePaymentPayload{
			Amount: canonicalMoneyPayload{
				Currency:   payload.Amount.Currency,
				MinorUnits: payload.Amount.MinorUnits,
			},
			MerchantID: payload.MerchantID,
			Reference:  payload.Reference,
		})
		if err != nil {
			return [32]byte{}, fmt.Errorf("marshal canonical payload: %w", err)
		}
		return sha256.Sum256(canonical), nil
	case refundPayload:
		canonical, err := json.Marshal(canonicalRefundPayload{
			Amount: canonicalMoneyPayload{
				Currency:   payload.Amount.Currency,
				MinorUnits: payload.Amount.MinorUnits,
			},
			PaymentID: payload.PaymentID,
			Reason:    payload.Reason,
		})
		if err != nil {
			return [32]byte{}, fmt.Errorf("marshal canonical payload: %w", err)
		}
		return sha256.Sum256(canonical), nil
	case authorizePayload:
		canonical, err := json.Marshal(payload)
		if err != nil {
			return [32]byte{}, fmt.Errorf("marshal canonical payload: %w", err)
		}
		return sha256.Sum256(canonical), nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return [32]byte{}, fmt.Errorf("marshal payload: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return [32]byte{}, fmt.Errorf("normalize payload: %w", err)
	}
	canonical, err := json.Marshal(generic)
	if err != nil {
		return [32]byte{}, fmt.Errorf("marshal canonical payload: %w", err)
	}
	return sha256.Sum256(canonical), nil
}

func validateIdempotencyKey(key string) error {
	if key == "" {
		return ErrIdempotencyKeyRequired
	}
	if len(key) > maxIdempotencyKeyLength {
		return fmt.Errorf("%w: maximum length is %d", ErrInvalidIdempotencyKey, maxIdempotencyKeyLength)
	}
	for _, r := range key {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: only visible ASCII characters are allowed", ErrInvalidIdempotencyKey)
		}
	}
	return nil
}

func (s *PaymentService) handleExistingIdempotency(ctx context.Context, rec IdempotencyRecord, hash [32]byte) (PaymentResult, error) {
	if rec.RequestHash != hash {
		return PaymentResult{}, ErrIdempotencyConflict
	}
	switch rec.State {
	case IdempotencyCompleted:
		return replayResult(rec), nil
	case IdempotencyInProgress:
		until := s.clock.Now().Add(s.idempotencyWaitTimeout)
		waited, err := s.idempotency.WaitForCompletion(ctx, rec.TenantID, rec.Operation, rec.Key, until)
		if err != nil {
			return PaymentResult{}, err
		}
		if waited.RequestHash != hash {
			return PaymentResult{}, ErrIdempotencyConflict
		}
		if waited.State == IdempotencyCompleted {
			return replayResult(waited), nil
		}
		return PaymentResult{InProgress: true, ResourceID: waited.ResourceID}, nil
	default:
		return PaymentResult{}, fmt.Errorf("unknown idempotency state %q", rec.State)
	}
}

func replayResult(rec IdempotencyRecord) PaymentResult {
	return PaymentResult{
		Replay: &StoredResponse{
			Status:      rec.ResponseStatus,
			ContentType: rec.ResponseContentType,
			Body:        rec.ResponseBody,
		},
		ResourceID: rec.ResourceID,
	}
}
