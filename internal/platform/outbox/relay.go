package outbox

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

	"github.com/ricardober93/nexo/internal/platform/observability"
)

const (
	defaultRelayBatchSize    = 50
	defaultRelayPollInterval = time.Second
	defaultRelayBaseBackoff  = time.Second
	defaultRelayMaxBackoff   = 5 * time.Minute
	maxRelayErrorLength      = 1000
)

// RelayEvent is one pending row read from platform_outbox.
type RelayEvent struct {
	ID            string
	TenantID      string
	AggregateType string
	AggregateID   string
	EventType     string
	EventVersion  string
	Payload       []byte
	TraceParent   string
	CreatedAt     time.Time
	Attempts      int
}

// RelayRecord is the broker-agnostic message to publish.
type RelayRecord struct {
	Event RelayEvent
	Topic string
	Key   string
}

// Broker publishes one record to the event broker.
type Broker interface {
	Publish(ctx context.Context, record RelayRecord) error
}

// RelayReport summarizes one relay batch.
type RelayReport struct {
	Published int
	Failed    int
}

// Relay publishes pending outbox events at least once and marks them.
type Relay struct {
	pool         *pgxpool.Pool
	broker       Broker
	batchSize    int
	pollInterval time.Duration
	baseBackoff  time.Duration
	maxBackoff   time.Duration
	now          func() time.Time
}

// RelayOption customizes a Relay.
type RelayOption func(*Relay)

// WithBatchSize configures the maximum events per batch.
func WithBatchSize(size int) RelayOption {
	return func(r *Relay) {
		if size > 0 {
			r.batchSize = size
		}
	}
}

// WithPollInterval configures the idle poll interval.
func WithPollInterval(interval time.Duration) RelayOption {
	return func(r *Relay) {
		if interval > 0 {
			r.pollInterval = interval
		}
	}
}

// WithBackoff configures the retry backoff bounds.
func WithBackoff(base, max time.Duration) RelayOption {
	return func(r *Relay) {
		if base > 0 {
			r.baseBackoff = base
		}
		if max > 0 {
			r.maxBackoff = max
		}
	}
}

// WithClock overrides the clock used for publication timestamps.
func WithClock(now func() time.Time) RelayOption {
	return func(r *Relay) {
		if now != nil {
			r.now = now
		}
	}
}

// NewRelay builds an outbox relay.
func NewRelay(pool *pgxpool.Pool, broker Broker, opts ...RelayOption) (*Relay, error) {
	if pool == nil || broker == nil {
		return nil, errors.New("outbox relay: pool and broker are required")
	}
	relay := &Relay{
		pool:         pool,
		broker:       broker,
		batchSize:    defaultRelayBatchSize,
		pollInterval: defaultRelayPollInterval,
		baseBackoff:  defaultRelayBaseBackoff,
		maxBackoff:   defaultRelayMaxBackoff,
		now:          func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(relay)
	}
	return relay, nil
}

// TopicFor returns the Kafka topic of an event type.
func TopicFor(eventType string) string {
	return "nexo." + eventType
}

// Envelope is the JSON message published to Kafka.
type Envelope struct {
	ID            string          `json:"id"`
	TenantID      string          `json:"tenant_id"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	Type          string          `json:"type"`
	Version       string          `json:"version"`
	Payload       json.RawMessage `json:"payload"`
	TraceParent   string          `json:"trace_parent,omitempty"`
	OccurredAt    time.Time       `json:"occurred_at"`
}

// Run polls the outbox until the context is cancelled.
func (r *Relay) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		report, err := r.ProcessBatch(ctx)
		if err != nil && ctx.Err() != nil {
			return nil
		}
		if err == nil && report.Published+report.Failed >= r.batchSize {
			timer.Reset(0)
			continue
		}
		timer.Reset(r.pollInterval)
	}
}

// ProcessBatch claims one batch with FOR UPDATE SKIP LOCKED, publishes it and
// marks each event. Publishing happens inside the transaction so a crash after
// publish and before commit leaves the event pending for an at-least-once
// resend; consumers deduplicate with the inbox.
func (r *Relay) ProcessBatch(ctx context.Context) (RelayReport, error) {
	now := r.now().UTC()
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return RelayReport{}, fmt.Errorf("begin outbox relay transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialize relay instances so an aggregate cannot be claimed by a later
	// batch while an earlier event for the same aggregate is still pending.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('platform_outbox_relay'))`); err != nil {
		return RelayReport{}, fmt.Errorf("lock outbox relay: %w", err)
	}

	rows, err := tx.Query(ctx, `
		SELECT id, tenant_id, aggregate_type, aggregate_id, event_type, event_version,
		       payload, trace_parent, created_at, attempts
		FROM platform_outbox
		WHERE published_at IS NULL
		  AND (next_attempt_at IS NULL OR next_attempt_at <= $1)
		  AND NOT EXISTS (
		      SELECT 1 FROM platform_outbox earlier
		      WHERE earlier.tenant_id = platform_outbox.tenant_id
		        AND earlier.aggregate_type = platform_outbox.aggregate_type
		        AND earlier.aggregate_id = platform_outbox.aggregate_id
		        AND earlier.published_at IS NULL
		        AND (earlier.created_at, earlier.id) < (platform_outbox.created_at, platform_outbox.id)
		  )
		ORDER BY created_at ASC, id ASC
		LIMIT $2
		FOR UPDATE SKIP LOCKED`, now, r.batchSize)
	if err != nil {
		return RelayReport{}, fmt.Errorf("claim outbox events: %w", err)
	}
	events := make([]RelayEvent, 0, r.batchSize)
	for rows.Next() {
		var event RelayEvent
		if err := rows.Scan(
			&event.ID,
			&event.TenantID,
			&event.AggregateType,
			&event.AggregateID,
			&event.EventType,
			&event.EventVersion,
			&event.Payload,
			&event.TraceParent,
			&event.CreatedAt,
			&event.Attempts,
		); err != nil {
			rows.Close()
			return RelayReport{}, fmt.Errorf("scan outbox event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return RelayReport{}, fmt.Errorf("iterate outbox events: %w", err)
	}
	rows.Close()

	report := RelayReport{}
	for _, event := range events {
		record := RelayRecord{
			Event: event,
			Topic: TopicFor(event.EventType),
			Key:   event.AggregateID,
		}
		evCtx := observability.ExtractTraceParent(ctx, event.TraceParent)
		evCtx, span := observability.StartSpan(evCtx, "outbox.relay", trace.WithAttributes(attribute.String("event.type", event.EventType), attribute.String("aggregate.type", event.AggregateType)))
		publishErr := r.broker.Publish(evCtx, record)
		if publishErr != nil {
			span.RecordError(publishErr)
			span.SetStatus(codes.Error, publishErr.Error())
		}
		span.End()
		if publishErr != nil {
			attempts := event.Attempts + 1
			nextAttempt := now.Add(r.backoff(attempts))
			if _, err := tx.Exec(ctx, `
				UPDATE platform_outbox
				SET attempts = $2,
				    next_attempt_at = $3,
				    last_error = $4
				WHERE id = $1 AND published_at IS NULL`,
				event.ID, attempts, nextAttempt, truncateError(publishErr.Error())); err != nil {
				return RelayReport{}, fmt.Errorf("record outbox failure: %w", err)
			}
			report.Failed++
			// Do not advance past a failed event: later events in the batch
			// may belong to the same aggregate and would be published out of
			// order.
			break
		}
		if _, err := tx.Exec(ctx, `
			UPDATE platform_outbox
			SET published_at = $2,
			    attempts = attempts + 1,
			    last_error = ''
			WHERE id = $1 AND published_at IS NULL`,
			event.ID, now); err != nil {
			return RelayReport{}, fmt.Errorf("mark outbox event published: %w", err)
		}
		report.Published++
	}
	if err := tx.Commit(ctx); err != nil {
		return RelayReport{}, fmt.Errorf("commit outbox relay transaction: %w", err)
	}
	return report, nil
}

func (r *Relay) backoff(attempts int) time.Duration {
	delay := r.baseBackoff
	for i := 1; i < attempts; i++ {
		if delay >= r.maxBackoff/2 {
			return r.maxBackoff
		}
		delay *= 2
	}
	if delay > r.maxBackoff {
		return r.maxBackoff
	}
	return delay
}

func truncateError(message string) string {
	if len(message) <= maxRelayErrorLength {
		return message
	}
	return message[:maxRelayErrorLength]
}
