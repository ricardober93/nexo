// Package inbox implements deduplicated event consumption, DLQ handling,
// replay and redrive over PostgreSQL and Kafka.
package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/outbox"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

const (
	defaultMaxAttempts = 3
	defaultBackoff     = 50 * time.Millisecond
)

// Event is a versioned domain event delivered to a consumer.
type Event struct {
	ID            string
	TenantID      string
	AggregateType string
	AggregateID   string
	Type          string
	Version       string
	Payload       []byte
	TraceParent   string
	OccurredAt    time.Time
	Topic         string
}

// Handler applies the effects of an event inside the consumer transaction.
type Handler interface {
	Handle(ctx context.Context, event Event) error
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, event Event) error

// Handle implements Handler.
func (f HandlerFunc) Handle(ctx context.Context, event Event) error {
	return f(ctx, event)
}

// UnitOfWork runs a tenant-scoped transaction.
type UnitOfWork interface {
	WithinTenantTx(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error
}

// Consumer processes events with atomic inbox deduplication and bounded
// retries before dead-lettering.
type Consumer struct {
	pool        *pgxpool.Pool
	uow         UnitOfWork
	name        string
	maxAttempts int
	backoff     time.Duration
	ids         idgen.UUIDv7
}

// ConsumerOption customizes a Consumer.
type ConsumerOption func(*Consumer)

// WithMaxAttempts configures the bounded retry count.
func WithMaxAttempts(attempts int) ConsumerOption {
	return func(c *Consumer) {
		if attempts > 0 {
			c.maxAttempts = attempts
		}
	}
}

// WithBackoff configures the delay between retries.
func WithBackoff(delay time.Duration) ConsumerOption {
	return func(c *Consumer) {
		if delay >= 0 {
			c.backoff = delay
		}
	}
}

// NewConsumer builds a named consumer.
func NewConsumer(pool *pgxpool.Pool, uow UnitOfWork, name string, opts ...ConsumerOption) (*Consumer, error) {
	if pool == nil || uow == nil || name == "" {
		return nil, errors.New("inbox consumer: pool, unit of work and name are required")
	}
	consumer := &Consumer{
		pool:        pool,
		uow:         uow,
		name:        name,
		maxAttempts: defaultMaxAttempts,
		backoff:     defaultBackoff,
	}
	for _, opt := range opts {
		opt(consumer)
	}
	return consumer, nil
}

// Name returns the consumer name used in the inbox key.
func (c *Consumer) Name() string { return c.name }

// Process applies an event with inbox deduplication in the same transaction as
// the handler effects. Duplicates are ignored. Handler failures are retried up
// to maxAttempts and then recorded in platform_dlq without blocking the caller.
func (c *Consumer) Process(ctx context.Context, event Event, handler Handler) error {
	if event.ID == "" || event.TenantID == "" {
		return errors.New("inbox consumer: event id and tenant are required")
	}
	if handler == nil {
		return errors.New("inbox consumer: handler is required")
	}
	ctx = observability.ExtractTraceParent(ctx, event.TraceParent)
	ctx, span := observability.StartSpan(ctx, "event.consume", trace.WithAttributes(attribute.String("tenant_id", event.TenantID), attribute.String("event.type", event.Type), attribute.String("aggregate.type", event.AggregateType)))
	defer span.End()
	var lastErr error
	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		err := c.uow.WithinTenantTx(ctx, event.TenantID, func(ctx context.Context) error {
			q := postgres.Querier(ctx, c.pool)
			tag, err := q.Exec(ctx, `
				INSERT INTO platform_inbox (consumer, event_id, tenant_id, processed_at)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (consumer, event_id) DO NOTHING`,
				c.name, event.ID, event.TenantID, time.Now().UTC())
			if err != nil {
				return fmt.Errorf("insert inbox: %w", err)
			}
			if tag.RowsAffected() == 0 {
				return nil
			}
			if err := handler.Handle(ctx, event); err != nil {
				return err
			}
			return nil
		})
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt < c.maxAttempts && c.backoff > 0 {
			timer := time.NewTimer(c.backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	if lastErr != nil {
		span.RecordError(lastErr)
		span.SetStatus(codes.Error, lastErr.Error())
	}
	if err := c.recordDLQ(ctx, event, lastErr); err != nil {
		return err
	}
	return nil
}

func (c *Consumer) recordDLQ(ctx context.Context, event Event, cause error) error {
	topic := event.Topic
	if topic == "" {
		topic = outbox.TopicFor(event.Type)
	}
	payload := event.Payload
	if !json.Valid(payload) {
		payload = []byte("{}")
	}
	reason := "unknown error"
	if cause != nil {
		reason = cause.Error()
	}
	return c.uow.WithinTenantTx(ctx, event.TenantID, func(ctx context.Context) error {
		occurredAt := event.OccurredAt.UTC()
		if event.OccurredAt.IsZero() {
			occurredAt = time.Now().UTC()
		}
		version := event.Version
		if version == "" {
			version = "v1"
		}
		_, err := postgres.Querier(ctx, c.pool).Exec(ctx, `
			INSERT INTO platform_dlq (
				id, tenant_id, consumer, event_id, topic, payload, reason, attempts, created_at,
				aggregate_type, aggregate_id, event_version, occurred_at, trace_parent
			) VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, $11, $12, $13, $14)`,
			c.ids.NewID("dlq"), event.TenantID, c.name, event.ID, topic,
			string(payload), reason, c.maxAttempts, time.Now().UTC(),
			event.AggregateType, event.AggregateID, version, occurredAt, event.TraceParent)
		if err != nil {
			return fmt.Errorf("record dlq: %w", err)
		}
		return nil
	})
}
