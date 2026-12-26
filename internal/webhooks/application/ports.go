// Package application implements webhook use cases and declares ports.
package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/webhooks/domain"
)

var (
	ErrEndpointNotFound = errors.New("webhook endpoint not found")
	ErrDeliveryNotFound = errors.New("webhook delivery not found")
	ErrInvalidCursor    = errors.New("invalid cursor")
	ErrDestination      = errors.New("webhook destination not allowed")
)

// Page is a cursor-paginated result.
type Page[T any] struct {
	Data       []T
	NextCursor string
}

// DeliveryCursor is the keyset position for deliveries.
type DeliveryCursor struct {
	CreatedAt time.Time
	ID        string
}

// EndpointStore persists webhook endpoints.
type EndpointStore interface {
	Create(ctx context.Context, endpoint domain.Endpoint) error
	List(ctx context.Context, tenantID string) ([]domain.Endpoint, error)
	Get(ctx context.Context, tenantID, id string) (domain.Endpoint, error)
	Delete(ctx context.Context, tenantID, id string, now time.Time) error
}

// DeliveryStore persists webhook deliveries.
type DeliveryStore interface {
	Insert(ctx context.Context, delivery domain.Delivery) error
	GetDelivery(ctx context.Context, tenantID, id string) (domain.Delivery, error)
	ListDeliveries(ctx context.Context, tenantID string, endpointID, status string, after *DeliveryCursor, limit int) ([]domain.Delivery, error)
	ListDeliveriesByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.Delivery, error)
	ListPending(ctx context.Context, now time.Time, limit int) ([]domain.Delivery, error)
	Update(ctx context.Context, delivery domain.Delivery) error
	Metrics(ctx context.Context) (DeliveryMetrics, error)
}

// DeliveryMetrics aggregates delivery metrics from persistence.
type DeliveryMetrics struct {
	Pending      map[string]int64
	Dead         map[string]int64
	Attempts     map[int]int64
	LatencySumMS map[int]int64
	LatencyCount map[int]int64
}

// Cipher encrypts and decrypts endpoint signing secrets.
type Cipher interface {
	Encrypt(plaintext []byte) ([]byte, error)
	Decrypt(ciphertext []byte) ([]byte, error)
}

// Dispatcher performs one signed HTTP delivery attempt.
type Dispatcher interface {
	Send(ctx context.Context, target domain.ResolvedTarget, req domain.DeliveryRequest) domain.DispatchResult
}

// UnitOfWork runs a tenant-scoped transaction.
type UnitOfWork interface {
	WithinTenantTx(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error
}

// AuditRecorder persists manual replay audit entries.
type AuditRecorder interface {
	Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, metadata string) error
}

// Clock returns the current time.
type Clock interface {
	Now() time.Time
}

// IDGenerator creates opaque identifiers.
type IDGenerator interface {
	NewID(prefix string) string
}

// DispatchReport summarizes one dispatch pass.
type DispatchReport struct {
	Scanned   int
	Delivered int
	Retried   int
	Dead      int
}
