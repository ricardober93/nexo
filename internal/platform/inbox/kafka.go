package inbox

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/segmentio/kafka-go"

	"github.com/ricardober93/nexo/internal/platform/outbox"
)

// KafkaRunner consumes event topics and delivers each message to a Consumer.
type KafkaRunner struct {
	brokers  []string
	groupID  string
	topics   []string
	consumer *Consumer
	handler  Handler
}

// NewKafkaRunner builds a Kafka consumer runner.
func NewKafkaRunner(brokers []string, groupID string, topics []string, consumer *Consumer, handler Handler) (*KafkaRunner, error) {
	if len(brokers) == 0 || groupID == "" || len(topics) == 0 || consumer == nil || handler == nil {
		return nil, fmt.Errorf("inbox kafka runner: missing configuration")
	}
	return &KafkaRunner{
		brokers:  append([]string(nil), brokers...),
		groupID:  groupID,
		topics:   append([]string(nil), topics...),
		consumer: consumer,
		handler:  handler,
	}, nil
}

// Run consumes until the context is cancelled.
func (r *KafkaRunner) Run(ctx context.Context) error {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     r.brokers,
		GroupID:     r.groupID,
		GroupTopics: r.topics,
		MinBytes:    1,
		MaxBytes:    1 << 20,
	})
	defer func() { _ = reader.Close() }()
	for {
		msg, err := reader.ReadMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read kafka event: %w", err)
		}
		var envelope outbox.Envelope
		if err := json.Unmarshal(msg.Value, &envelope); err != nil {
			return fmt.Errorf("decode kafka event: %w", err)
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
			Topic:         msg.Topic,
		}
		if err := r.consumer.Process(ctx, event, r.handler); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}
