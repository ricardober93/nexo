package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/segmentio/kafka-go"
)

// KafkaBroker publishes relay records to Kafka partitioned by aggregate_id.
type KafkaBroker struct {
	writer *kafka.Writer
}

// NewKafkaBroker builds a Kafka broker adapter.
func NewKafkaBroker(brokers []string) *KafkaBroker {
	return &KafkaBroker{
		writer: &kafka.Writer{
			Addr:                   kafka.TCP(brokers...),
			Balancer:               &kafka.Hash{},
			RequiredAcks:           kafka.RequireAll,
			AllowAutoTopicCreation: true,
			MaxAttempts:            1,
			BatchTimeout:           10 * time.Millisecond,
			WriteBackoffMin:        20 * time.Millisecond,
			WriteBackoffMax:        100 * time.Millisecond,
		},
	}
}

// Publish writes one event envelope to its topic using aggregate_id as key.
func (b *KafkaBroker) Publish(ctx context.Context, record RelayRecord) error {
	envelope := Envelope{
		ID:            record.Event.ID,
		TenantID:      record.Event.TenantID,
		AggregateType: record.Event.AggregateType,
		AggregateID:   record.Event.AggregateID,
		Type:          record.Event.EventType,
		Version:       record.Event.EventVersion,
		Payload:       json.RawMessage(record.Event.Payload),
		TraceParent:   record.Event.TraceParent,
		OccurredAt:    record.Event.CreatedAt.UTC(),
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("encode event envelope: %w", err)
	}
	if err := b.writer.WriteMessages(ctx, kafka.Message{
		Topic: record.Topic,
		Key:   []byte(record.Key),
		Value: raw,
		Time:  record.Event.CreatedAt.UTC(),
	}); err != nil {
		return fmt.Errorf("publish event %s: %w", record.Event.ID, err)
	}
	return nil
}

// Close releases the Kafka writer.
func (b *KafkaBroker) Close() error {
	return b.writer.Close()
}

var _ Broker = (*KafkaBroker)(nil)
