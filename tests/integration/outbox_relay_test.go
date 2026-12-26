package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
	"github.com/testcontainers/testcontainers-go"
	tckafka "github.com/testcontainers/testcontainers-go/modules/kafka"

	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	paymentapplication "github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/platform/inbox"
	"github.com/ricardober93/nexo/internal/platform/outbox"
	"github.com/ricardober93/nexo/internal/providers/adapters/stub"
)

type failingEventPublisher struct{}

func (failingEventPublisher) Publish(context.Context, ...paymentapplication.Event) error {
	return errors.New("outbox unavailable")
}

func TestOutboxEventAtomicWithPaymentTransaction(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api, _, _ := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	created := createPayment(t, api, merchantID, 70000, "EUR", "order-outbox-atomic")
	authorizePayment(t, api, created.ID)
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.authorized.v1'`, tenantID, created.ID); got != 1 {
		t.Fatalf("authorized events after authorize = %d, want 1", got)
	}

	svc := newPaymentServiceForTestWithEvents(t, stub.New(), 300, 0, failingEventPublisher{})
	if _, err := svc.CapturePayment(context.Background(), paymentapplication.CapturePaymentCommand{
		TenantID:  tenantID,
		PaymentID: created.ID,
	}); err == nil {
		t.Fatal("CapturePayment() with failing outbox error = nil, want error")
	}
	if got := scalarString(t, `SELECT status FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, created.ID); got != "PROCESSING" {
		t.Fatalf("payment status after failed outbox = %s, want PROCESSING (settlement rolled back)", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM ledger_journal_entries WHERE tenant_id = $1 AND payment_id = $2 AND source_type = 'capture'`, tenantID, created.ID); got != 0 {
		t.Fatalf("capture ledger entries after failed outbox = %d, want 0", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.captured.v1'`, tenantID, created.ID); got != 0 {
		t.Fatalf("captured events after failed outbox = %d, want 0", got)
	}

	normal := capturedPayment(t, api, merchantID, 70000, "order-outbox-atomic-normal")
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.captured.v1'`, tenantID, normal.ID); got != 1 {
		t.Fatalf("captured events after capture = %d, want 1", got)
	}
}

type receivedEnvelope struct {
	Envelope outbox.Envelope
	Key      string
}

func readTopicUntil(t *testing.T, brokers []string, topic string, want int, match func(receivedEnvelope) bool, timeout time.Duration) []receivedEnvelope {
	t.Helper()
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     brokers,
		Topic:       topic,
		Partition:   0,
		StartOffset: kafka.FirstOffset,
		MinBytes:    1,
		MaxBytes:    1 << 20,
	})
	defer func() { _ = reader.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out := make([]receivedEnvelope, 0, want)
	for len(out) < want {
		msg, err := reader.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("read topic %s: %v (matched %d, want %d)", topic, err, len(out), want)
		}
		var envelope outbox.Envelope
		if err := json.Unmarshal(msg.Value, &envelope); err != nil {
			t.Fatalf("decode kafka envelope: %v", err)
		}
		received := receivedEnvelope{Envelope: envelope, Key: string(msg.Key)}
		if match == nil || match(received) {
			out = append(out, received)
		}
	}
	return out
}

type failOnceBroker struct {
	failed    bool
	published []string
}

func (b *failOnceBroker) Publish(_ context.Context, record outbox.RelayRecord) error {
	if !b.failed {
		b.failed = true
		return errors.New("transient broker failure")
	}
	b.published = append(b.published, record.Event.ID)
	return nil
}

func TestOutboxRelayDoesNotSkipEarlierAggregateEvent(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DELETE FROM platform_outbox`); err != nil {
		t.Fatalf("clear platform_outbox: %v", err)
	}
	tenantID := uniqueTenantID(t)
	paymentID := "pay_order_" + tenantID
	base := time.Now().UTC().Add(-time.Minute)
	for i, item := range []struct {
		id     string
		event  string
		offset time.Duration
	}{
		{"evt_order_1", "payment.authorized.v1", 0},
		{"evt_order_2", "payment.captured.v1", time.Second},
	} {
		payload := `{"payment_id":"` + paymentID + `","status":"OK"}`
		if _, err := pool.Exec(ctx, `
			INSERT INTO platform_outbox (
				id, tenant_id, aggregate_type, aggregate_id, event_type, event_version, payload, created_at
			) VALUES ($1, $2, 'payment', $3, $4, 'v1', $5::jsonb, $6)`,
			item.id, tenantID, paymentID, item.event, payload, base.Add(item.offset)); err != nil {
			t.Fatalf("insert outbox event %d: %v", i, err)
		}
	}
	broker := &failOnceBroker{}
	relay, err := outbox.NewRelay(pool, broker,
		outbox.WithBatchSize(10),
		outbox.WithBackoff(time.Millisecond, 5*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewRelay() unexpected error = %v", err)
	}
	report, err := relay.ProcessBatch(ctx)
	if err != nil {
		t.Fatalf("first ProcessBatch() unexpected error = %v", err)
	}
	if report.Failed != 1 || report.Published != 0 || len(broker.published) != 0 {
		t.Fatalf("first batch report=%+v published=%v, want only first event failed", report, broker.published)
	}
	time.Sleep(10 * time.Millisecond)
	report, err = relay.ProcessBatch(ctx)
	if err != nil {
		t.Fatalf("second ProcessBatch() unexpected error = %v", err)
	}
	if report.Published != 1 || len(broker.published) != 1 || broker.published[0] != "evt_order_1" {
		t.Fatalf("second batch report=%+v published=%v, want first event only", report, broker.published)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND id = 'evt_order_2' AND published_at IS NULL`, tenantID); got != 1 {
		t.Fatalf("later same-aggregate event published before earlier = %d pending, want 1", got)
	}
	report, err = relay.ProcessBatch(ctx)
	if err != nil {
		t.Fatalf("third ProcessBatch() unexpected error = %v", err)
	}
	if report.Published != 1 || len(broker.published) != 2 || broker.published[1] != "evt_order_2" {
		t.Fatalf("third batch report=%+v published=%v, want second event after first", report, broker.published)
	}
}

func createKafkaTopics(t *testing.T, brokers []string, topics ...string) {
	t.Helper()
	conn, err := kafka.Dial("tcp", brokers[0])
	if err != nil {
		t.Fatalf("dial kafka: %v", err)
	}
	defer func() { _ = conn.Close() }()
	configs := make([]kafka.TopicConfig, 0, len(topics))
	for _, topic := range topics {
		configs = append(configs, kafka.TopicConfig{Topic: topic, NumPartitions: 1, ReplicationFactor: 1})
	}
	if err := conn.CreateTopics(configs...); err != nil {
		t.Fatalf("create kafka topics: %v", err)
	}
}

func TestOutboxRelayKafkaDownResendAndOrder(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	kafkaContainer, err := tckafka.Run(ctx, "confluentinc/confluent-local:7.5.0", tckafka.WithClusterID("nexo-test"))
	if err != nil {
		t.Fatalf("start kafka container: %v", err)
	}
	testcontainers.CleanupContainer(t, kafkaContainer)
	brokers, err := kafkaContainer.Brokers(ctx)
	if err != nil {
		t.Fatalf("resolve kafka brokers: %v", err)
	}
	createKafkaTopics(t, brokers,
		outbox.TopicFor("payment.authorized.v1"),
		outbox.TopicFor("payment.captured.v1"),
		outbox.TopicFor("payment.failed.v1"),
		outbox.TopicFor("payment.canceled.v1"),
		outbox.TopicFor("payment.refunded.v1"),
		outbox.TopicFor("payment.partially_refunded.v1"),
	)

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	// Isolate the relay batch from events left pending by earlier tests.
	if _, err := pool.Exec(ctx, `DELETE FROM platform_outbox`); err != nil {
		t.Fatalf("clear platform_outbox: %v", err)
	}

	tenantID := uniqueTenantID(t)
	api, _, _ := startProviderAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	payment := capturedPayment(t, api, merchantID, 100000, "order-outbox-relay")
	capturedEventID := scalarString(t, `SELECT id FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.captured.v1'`, tenantID, payment.ID)

	// Kafka unavailable: events stay pending with backoff and error recorded.
	badBroker := outbox.NewKafkaBroker([]string{"127.0.0.1:1"})
	badRelay, err := outbox.NewRelay(pool, badBroker,
		outbox.WithBatchSize(10),
		outbox.WithPollInterval(10*time.Millisecond),
		outbox.WithBackoff(10*time.Millisecond, 50*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewRelay(bad) unexpected error = %v", err)
	}
	report, err := badRelay.ProcessBatch(ctx)
	if err != nil {
		t.Fatalf("ProcessBatch(bad) unexpected error = %v", err)
	}
	if report.Failed == 0 {
		t.Fatalf("bad relay report = %+v, want failures", report)
	}
	_ = badBroker.Close()
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND id = $2 AND published_at IS NULL`, tenantID, capturedEventID); got != 1 {
		t.Fatalf("captured event pending after kafka down = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND published_at IS NULL AND attempts >= 1 AND last_error <> '' AND next_attempt_at IS NOT NULL`, tenantID); got < 1 {
		t.Fatalf("events with recorded relay failure = %d, want at least 1", got)
	}
	time.Sleep(80 * time.Millisecond)

	// Kafka returns: the pending events are published.
	goodBroker := outbox.NewKafkaBroker(brokers)
	t.Cleanup(func() { _ = goodBroker.Close() })
	goodRelay, err := outbox.NewRelay(pool, goodBroker,
		outbox.WithBatchSize(10),
		outbox.WithPollInterval(10*time.Millisecond),
		outbox.WithBackoff(10*time.Millisecond, 50*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewRelay(good) unexpected error = %v", err)
	}
	publishedTotal := 0
	for i := 0; i < 5; i++ {
		report, err = goodRelay.ProcessBatch(ctx)
		if err != nil {
			t.Fatalf("ProcessBatch(good) unexpected error = %v", err)
		}
		publishedTotal += report.Published
		if report.Failed != 0 {
			lastErr := scalarString(t, `SELECT last_error FROM platform_outbox WHERE tenant_id = $1 AND id = $2`, tenantID, capturedEventID)
			t.Fatalf("good relay report = %+v, last_error=%s brokers=%v", report, lastErr, brokers)
		}
		if scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND id = $2 AND published_at IS NOT NULL`, tenantID, capturedEventID) == 1 {
			break
		}
	}
	if publishedTotal < 2 {
		t.Fatalf("good relay published total = %d, want >=2", publishedTotal)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND id = $2 AND published_at IS NOT NULL`, tenantID, capturedEventID); got != 1 {
		t.Fatalf("captured event published = %d, want 1", got)
	}

	messages := readTopicUntil(t, brokers, outbox.TopicFor("payment.captured.v1"), 1, func(message receivedEnvelope) bool {
		return message.Envelope.ID == capturedEventID
	}, 15*time.Second)
	if messages[0].Key != payment.ID || messages[0].Envelope.AggregateID != payment.ID || messages[0].Envelope.TenantID != tenantID ||
		messages[0].Envelope.Type != "payment.captured.v1" || messages[0].Envelope.Version != "v1" {
		t.Fatalf("captured kafka message = %+v", messages[0])
	}
	var capturedPayload struct {
		PaymentID string `json:"payment_id"`
		Status    string `json:"status"`
	}
	if err := json.Unmarshal(messages[0].Envelope.Payload, &capturedPayload); err != nil {
		t.Fatalf("decode captured payload: %v", err)
	}
	if capturedPayload.PaymentID != payment.ID || capturedPayload.Status != "CAPTURED" {
		t.Fatalf("captured payload = %+v", capturedPayload)
	}

	// Simulate a relay crash after publishing and before marking: the row is
	// pending again and is republished, producing a deliberate duplicate.
	if err := execSQLErr(t, `UPDATE platform_outbox SET published_at = NULL WHERE id = $1`, capturedEventID); err != nil {
		t.Fatalf("reset captured event published_at: %v", err)
	}
	if _, err := goodRelay.ProcessBatch(ctx); err != nil {
		t.Fatalf("ProcessBatch(duplicate) unexpected error = %v", err)
	}
	duplicates := readTopicUntil(t, brokers, outbox.TopicFor("payment.captured.v1"), 2, func(message receivedEnvelope) bool {
		return message.Envelope.ID == capturedEventID
	}, 15*time.Second)
	if len(duplicates) != 2 {
		t.Fatalf("captured event deliveries = %d, want 2 after simulated crash", len(duplicates))
	}

	// Two events of the same payment and type are published in order with the
	// same aggregate key.
	firstRefund := postRefund(t, api, payment.ID, newKey("outbox-refund-1"), 20000, "first")
	if firstRefund.Status != http.StatusCreated {
		t.Fatalf("first refund status = %d body=%s", firstRefund.Status, firstRefund.Body)
	}
	secondRefund := postRefund(t, api, payment.ID, newKey("outbox-refund-2"), 30000, "second")
	if secondRefund.Status != http.StatusCreated {
		t.Fatalf("second refund status = %d body=%s", secondRefund.Status, secondRefund.Body)
	}
	firstRefundDTO := decodeRefund(t, firstRefund)
	secondRefundDTO := decodeRefund(t, secondRefund)
	for i := 0; i < 5; i++ {
		if _, err := goodRelay.ProcessBatch(ctx); err != nil {
			t.Fatalf("ProcessBatch(refunds) unexpected error = %v", err)
		}
		if scalarInt(t, `SELECT count(*) FROM platform_outbox WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.partially_refunded.v1' AND published_at IS NOT NULL`, tenantID, payment.ID) == 2 {
			break
		}
	}
	refundMessages := readTopicUntil(t, brokers, outbox.TopicFor("payment.partially_refunded.v1"), 2, func(message receivedEnvelope) bool {
		return message.Envelope.AggregateID == payment.ID
	}, 15*time.Second)
	seen := make([]string, 0, 2)
	for _, message := range refundMessages {
		if message.Key != payment.ID {
			t.Fatalf("refund message key = %q, want %s", message.Key, payment.ID)
		}
		var payload struct {
			RefundID string `json:"refund_id"`
		}
		if err := json.Unmarshal(message.Envelope.Payload, &payload); err != nil {
			t.Fatalf("decode refund payload: %v", err)
		}
		seen = append(seen, payload.RefundID)
	}
	if len(seen) != 2 || seen[0] != firstRefundDTO.ID || seen[1] != secondRefundDTO.ID {
		t.Fatalf("refund event order = %+v, want [%s %s]", seen, firstRefundDTO.ID, secondRefundDTO.ID)
	}

	// Audited replay from Kafka offsets through the deduplicated inbox.
	audit := inbox.NewIdentityAuditRecorder(identitypostgres.NewAuditRecorder(pool))
	operator, err := inbox.NewOperator(pool, audit, 2, time.Millisecond)
	if err != nil {
		t.Fatalf("NewOperator() unexpected error = %v", err)
	}
	if err := operator.RegisterConsumer("payment-projection", inbox.NewPaymentProjectionHandler(pool)); err != nil {
		t.Fatalf("RegisterConsumer() unexpected error = %v", err)
	}
	replayReport, err := operator.ReplayKafka(ctx, brokers, "payment-projection", outbox.TopicFor("payment.captured.v1"), 0, 0, "operator-1", "kafka replay test")
	if err != nil {
		t.Fatalf("ReplayKafka() unexpected error = %v", err)
	}
	if replayReport.Scanned != 1 {
		t.Fatalf("kafka replay scanned = %d, want 1", replayReport.Scanned)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, payment.ID); got != "CAPTURED" {
		t.Fatalf("projection after kafka replay = %s, want CAPTURED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND action = 'events.replay' AND resource_type = 'kafka' AND actor = 'operator-1'`, tenantID); got != 1 {
		t.Fatalf("kafka replay audit records = %d, want 1", got)
	}
}
