// Package outbox persists domain events transactionally in platform_outbox.
// The relay to Kafka arrives with event-driven-architecture.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/postgres"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Publisher implements application.EventPublisher over platform_outbox using
// the transaction stored in the context.
type Publisher struct {
	pool *pgxpool.Pool
}

// NewPublisher builds an outbox publisher over a pgx pool.
func NewPublisher(pool *pgxpool.Pool) *Publisher {
	return &Publisher{pool: pool}
}

// Publish appends the events inside the current transaction. If any insert
// fails the caller's transaction rolls back together with the state change.
func (p *Publisher) Publish(ctx context.Context, events ...application.Event) error {
	if p == nil || p.pool == nil {
		return errors.New("outbox: pool is required")
	}
	q := postgres.Querier(ctx, p.pool)
	ctx, span := observability.StartSpan(ctx, "outbox.publish", trace.WithAttributes(
		attribute.Int("event.count", len(events)),
	))
	defer span.End()
	for _, event := range events {
		if err := postgres.RequireTenant(event.TenantID); err != nil {
			return err
		}
		if event.ID == "" || event.AggregateType == "" || event.AggregateID == "" ||
			event.Type == "" || event.Version == "" {
			return errors.New("outbox: incomplete event")
		}
		if !json.Valid(event.Payload) {
			return errors.New("outbox: invalid event payload")
		}
		traceParent := observability.TraceParent(ctx)
		if traceParent == "" {
			traceParent = event.TraceParent
		}
		occurredAt := event.OccurredAt.UTC()
		if event.OccurredAt.IsZero() {
			occurredAt = time.Now().UTC()
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO platform_outbox (
				id, tenant_id, aggregate_type, aggregate_id, event_type,
				event_version, payload, trace_parent, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)`,
			event.ID,
			event.TenantID,
			event.AggregateType,
			event.AggregateID,
			event.Type,
			event.Version,
			string(event.Payload),
			traceParent,
			occurredAt,
		); err != nil {
			return fmt.Errorf("outbox: insert event: %w", err)
		}
	}
	return nil
}

var _ application.EventPublisher = (*Publisher)(nil)
