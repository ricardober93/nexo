package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"

	"github.com/ricardober93/nexo/internal/platform/outbox"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// Operator coordinates consumers, audited replay and DLQ redrive.
type Operator struct {
	pool     *pgxpool.Pool
	uow      *postgres.UnitOfWork
	audit    AuditRecorder
	consumer map[string]*Consumer
	handlers map[string]Handler
}

// NewOperator builds an operator with registered consumers and handlers.
func NewOperator(pool *pgxpool.Pool, audit AuditRecorder, maxAttempts int, backoff time.Duration) (*Operator, error) {
	if pool == nil || audit == nil {
		return nil, errors.New("inbox operator: pool and audit recorder are required")
	}
	return &Operator{
		pool:     pool,
		uow:      postgres.NewUnitOfWork(pool),
		audit:    audit,
		consumer: map[string]*Consumer{},
		handlers: map[string]Handler{},
	}, nil
}

// RegisterConsumer registers a named consumer with its handler.
func (o *Operator) RegisterConsumer(name string, handler Handler, opts ...ConsumerOption) error {
	consumer, err := NewConsumer(o.pool, o.uow, name, opts...)
	if err != nil {
		return err
	}
	o.consumer[name] = consumer
	o.handlers[name] = handler
	return nil
}

// Consumer returns a registered consumer.
func (o *Operator) Consumer(name string) (*Consumer, bool) {
	consumer, ok := o.consumer[name]
	return consumer, ok
}

// ReplayReport summarizes an audited replay.
type ReplayReport struct {
	Scanned int
	Tenants []string
}

// ReplayOutbox replays outbox events in the inclusive ID range through the
// consumer inbox and records an audit entry per tenant.
func (o *Operator) ReplayOutbox(ctx context.Context, consumerName, fromID, toID, actor, reason string) (ReplayReport, error) {
	if err := validateOperatorCommand(consumerName, actor, reason); err != nil {
		return ReplayReport{}, err
	}
	consumer, ok := o.consumer[consumerName]
	if !ok {
		return ReplayReport{}, fmt.Errorf("inbox operator: unknown consumer %q", consumerName)
	}
	handler := o.handlers[consumerName]
	rows, err := o.pool.Query(ctx, `
		SELECT id, tenant_id, aggregate_type, aggregate_id, event_type, event_version,
		       payload, trace_parent, created_at
		FROM platform_outbox
		WHERE id >= $1 AND id <= $2
		ORDER BY created_at ASC, id ASC`, fromID, toID)
	if err != nil {
		return ReplayReport{}, fmt.Errorf("read outbox range: %w", err)
	}
	events := make([]Event, 0)
	for rows.Next() {
		var event Event
		if err := rows.Scan(
			&event.ID, &event.TenantID, &event.AggregateType, &event.AggregateID,
			&event.Type, &event.Version, &event.Payload, &event.TraceParent, &event.OccurredAt,
		); err != nil {
			rows.Close()
			return ReplayReport{}, fmt.Errorf("scan outbox event: %w", err)
		}
		event.Topic = outbox.TopicFor(event.Type)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ReplayReport{}, fmt.Errorf("iterate outbox events: %w", err)
	}
	rows.Close()

	tenants := map[string]bool{}
	for _, event := range events {
		if err := consumer.Process(ctx, event, handler); err != nil {
			return ReplayReport{}, err
		}
		tenants[event.TenantID] = true
	}
	metadata, err := EncodeAuditMetadata(map[string]any{
		"consumer": consumerName,
		"from":     fromID,
		"to":       toID,
		"reason":   reason,
		"count":    len(events),
	})
	if err != nil {
		return ReplayReport{}, err
	}
	report := ReplayReport{Scanned: len(events)}
	for tenantID := range tenants {
		report.Tenants = append(report.Tenants, tenantID)
		if err := o.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
			return o.audit.Record(ctx, AuditEntry{
				TenantID:     tenantID,
				Actor:        actor,
				Action:       "events.replay",
				ResourceType: "platform_outbox",
				ResourceID:   fromID + ".." + toID,
				Metadata:     metadata,
			})
		}); err != nil {
			return ReplayReport{}, err
		}
	}
	return report, nil
}

// ReplayKafka replays messages from one Kafka topic partition offset range
// through the consumer inbox and records an audit entry per tenant.
func (o *Operator) ReplayKafka(ctx context.Context, brokers []string, consumerName, topic string, fromOffset, toOffset int64, actor, reason string) (ReplayReport, error) {
	if err := validateOperatorCommand(consumerName, actor, reason); err != nil {
		return ReplayReport{}, err
	}
	if len(brokers) == 0 || topic == "" || fromOffset < 0 || toOffset < fromOffset {
		return ReplayReport{}, errors.New("inbox operator: brokers, topic and valid offset range are required")
	}
	consumer, ok := o.consumer[consumerName]
	if !ok {
		return ReplayReport{}, fmt.Errorf("inbox operator: unknown consumer %q", consumerName)
	}
	handler := o.handlers[consumerName]
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     brokers,
		Topic:       topic,
		Partition:   0,
		StartOffset: fromOffset,
		MinBytes:    1,
		MaxBytes:    1 << 20,
	})
	defer func() { _ = reader.Close() }()

	tenants := map[string]bool{}
	scanned := 0
	for {
		msg, err := reader.ReadMessage(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				break
			}
			return ReplayReport{}, fmt.Errorf("read kafka replay: %w", err)
		}
		if msg.Offset > toOffset {
			break
		}
		var envelope outbox.Envelope
		if err := json.Unmarshal(msg.Value, &envelope); err != nil {
			return ReplayReport{}, fmt.Errorf("decode replay envelope: %w", err)
		}
		event := Event{
			ID:            envelope.ID,
			TenantID:      envelope.TenantID,
			AggregateType: envelope.AggregateType,
			AggregateID:   envelope.AggregateID,
			Type:          envelope.Type,
			Version:       envelope.Version,
			Payload:       envelope.Payload,
			TraceParent:   envelope.TraceParent,
			OccurredAt:    envelope.OccurredAt,
			Topic:         topic,
		}
		if err := consumer.Process(ctx, event, handler); err != nil {
			return ReplayReport{}, err
		}
		tenants[event.TenantID] = true
		scanned++
		if msg.Offset == toOffset {
			break
		}
	}
	metadata, err := EncodeAuditMetadata(map[string]any{
		"consumer":    consumerName,
		"source":      "kafka",
		"topic":       topic,
		"from_offset": fromOffset,
		"to_offset":   toOffset,
		"reason":      reason,
		"count":       scanned,
	})
	if err != nil {
		return ReplayReport{}, err
	}
	report := ReplayReport{Scanned: scanned}
	for tenantID := range tenants {
		report.Tenants = append(report.Tenants, tenantID)
		if err := o.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
			return o.audit.Record(ctx, AuditEntry{
				TenantID:     tenantID,
				Actor:        actor,
				Action:       "events.replay",
				ResourceType: "kafka",
				ResourceID:   fmt.Sprintf("%s:%d..%d", topic, fromOffset, toOffset),
				Metadata:     metadata,
			})
		}); err != nil {
			return ReplayReport{}, err
		}
	}
	return report, nil
}

// RedriveDLQ reprocesses one dead-lettered event through its consumer inbox,
// marks it redriven and records an audit entry.
func (o *Operator) RedriveDLQ(ctx context.Context, dlqID, actor, reason string) error {
	if strings.TrimSpace(dlqID) == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("inbox operator: dlq message, actor and reason are required")
	}
	var (
		tenantID      string
		consumerN     string
		eventID       string
		topic         string
		payload       []byte
		attempts      int
		aggregateType string
		aggregateID   string
		eventVersion  string
		occurredAt    time.Time
		traceParent   string
	)
	if err := o.pool.QueryRow(ctx, `
		SELECT tenant_id, consumer, event_id, topic, payload, attempts,
		       aggregate_type, aggregate_id, event_version, occurred_at, trace_parent
		FROM platform_dlq
		WHERE id = $1 AND redriven_at IS NULL`, dlqID).Scan(
		&tenantID, &consumerN, &eventID, &topic, &payload, &attempts,
		&aggregateType, &aggregateID, &eventVersion, &occurredAt, &traceParent); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("inbox operator: dlq message not found or already redriven")
		}
		return fmt.Errorf("load dlq message: %w", err)
	}
	consumer, ok := o.consumer[consumerN]
	if !ok {
		return fmt.Errorf("inbox operator: unknown consumer %q", consumerN)
	}
	handler := o.handlers[consumerN]
	eventType := strings.TrimPrefix(topic, "nexo.")
	if eventVersion == "" {
		eventVersion = "v1"
	}
	at := time.Now().UTC()
	if !occurredAt.IsZero() {
		at = occurredAt.UTC()
	}
	event := Event{
		ID:            eventID,
		TenantID:      tenantID,
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		Type:          eventType,
		Version:       eventVersion,
		Payload:       payload,
		TraceParent:   traceParent,
		OccurredAt:    at,
		Topic:         topic,
	}
	if err := consumer.Process(ctx, event, handler); err != nil {
		return err
	}
	var processed int
	if err := o.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		return postgres.Querier(ctx, o.pool).QueryRow(ctx,
			`SELECT count(*) FROM platform_inbox WHERE consumer = $1 AND event_id = $2`,
			consumerN, eventID).Scan(&processed)
	}); err != nil {
		return fmt.Errorf("check redrive inbox: %w", err)
	}
	if processed == 0 {
		return errors.New("inbox operator: redrive failed and the event was dead-lettered again")
	}
	metadata, err := EncodeAuditMetadata(map[string]any{
		"consumer": consumerN,
		"dlq_id":   dlqID,
		"reason":   reason,
		"attempts": attempts,
	})
	if err != nil {
		return err
	}
	return o.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		if _, err := postgres.Querier(ctx, o.pool).Exec(ctx, `
			UPDATE platform_dlq SET redriven_at = $2
			WHERE tenant_id = $1 AND id = $3 AND redriven_at IS NULL`,
			tenantID, time.Now().UTC(), dlqID); err != nil {
			return fmt.Errorf("mark dlq redriven: %w", err)
		}
		return o.audit.Record(ctx, AuditEntry{
			TenantID:     tenantID,
			Actor:        actor,
			Action:       "events.dlq.redriven",
			ResourceType: "platform_dlq",
			ResourceID:   dlqID,
			Metadata:     metadata,
		})
	})
}

func validateOperatorCommand(consumerName, actor, reason string) error {
	if strings.TrimSpace(consumerName) == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("inbox operator: consumer, actor and reason are required")
	}
	return nil
}
