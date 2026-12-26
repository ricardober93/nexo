//go:build chaos

package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

type chaosEnvelope struct {
	ID            string          `json:"id"`
	TenantID      string          `json:"tenant_id"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	Type          string          `json:"type"`
	Version       string          `json:"version"`
	Payload       json.RawMessage `json:"payload"`
	OccurredAt    time.Time       `json:"occurred_at"`
}

func TestDuplicateEvents(t *testing.T) {
	env := harness.Start(t, harness.Options{})
	var (
		mu     sync.Mutex
		counts = make(map[string]int)
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eventID := r.Header.Get("Nexo-Event-Id")
		mu.Lock()
		counts[eventID]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	endpointID := env.RegisterWebhookEndpoint(t, receiver.URL+"/hook", []string{"payment.captured.v1"})
	payment := env.CreatePayment(t, 45678, "EUR", "chaos-duplicate-events")
	status, authPayment, raw := env.AuthorizePayment(t, payment.ID, "chaos-dup-auth-"+payment.ID)
	if status != http.StatusOK || authPayment.Status != "AUTHORIZED" {
		t.Fatalf("authorize status=%d payment=%+v body=%s", status, authPayment, raw)
	}
	status, captured, raw := env.CapturePayment(t, payment.ID)
	if status != http.StatusOK || captured.Status != "CAPTURED" {
		t.Fatalf("capture status=%d payment=%+v body=%s", status, captured, raw)
	}

	const topic = "nexo.payment.captured.v1"
	message, envelope := readKafkaEnvelope(t, env.KafkaBrokers, topic, payment.ID, "payment.captured.v1")
	deliveries := waitDeliveries(t, env, endpointID, 1, 20*time.Second)
	if deliveries[0].EventID != envelope.ID {
		t.Fatalf("original delivery event id = %s, want %s", deliveries[0].EventID, envelope.ID)
	}

	start := time.Now()
	publishKafkaMessage(t, env.KafkaBrokers, topic, message.Key, message.Value, message.Time)
	publishKafkaMessage(t, env.KafkaBrokers, topic, message.Key, message.Value, message.Time)
	time.Sleep(time.Second)
	detection := time.Since(start)

	mu.Lock()
	deliveredCount := counts[envelope.ID]
	mu.Unlock()
	if deliveredCount != 1 {
		t.Fatalf("webhook deliveries for duplicated event = %d, want 1", deliveredCount)
	}
	deliveries = waitDeliveries(t, env, endpointID, 1, 5*time.Second)
	if len(deliveries) != 1 || deliveries[0].EventID != envelope.ID || deliveries[0].Status != "DELIVERED" {
		t.Fatalf("deliveries after duplicated events = %+v, want single DELIVERED", deliveries)
	}
	if got := timelineLedgerEntries(t, env, payment.ID); countCaptureEntries(got) != 1 {
		t.Fatalf("capture ledger entries after duplicate events = %d, want 1", countCaptureEntries(got))
	}
	invariants := env.AssertFinancialInvariants(t)
	logChaosReport(t, Report{
		Experiment:    "TestDuplicateEvents",
		InjectedFault: "evento payment.captured.v1 publicado tres veces en Kafka",
		Invariants:    invariants,
		DetectionTime: detection,
		RecoveryTime:  0,
		Environment:   env.Environment(),
		Date:          time.Now().UTC(),
		Reproduced:    true,
	})
}

func TestHighLatencyExceedsDeadline(t *testing.T) {
	env := harness.Start(t, harness.Options{})
	payment := env.CreatePayment(t, 56789, "EUR", "chaos-high-latency")
	env.CutProviderResponse("alpha-pay", 2500*time.Millisecond)
	start := time.Now()
	status, authorized, raw := env.AuthorizePayment(t, payment.ID, "chaos-latency-auth-"+payment.ID)
	detection := time.Since(start)
	if status != http.StatusAccepted {
		t.Fatalf("authorize status=%d, want 202 uncertain result; body=%s", status, raw)
	}
	if authorized.Status != "UNKNOWN" {
		t.Fatalf("payment status=%s, want UNKNOWN (not success)", authorized.Status)
	}
	if detection >= 1500*time.Millisecond {
		t.Fatalf("authorize took %s, want deadline-limited uncertain result before 1500ms", detection)
	}
	env.RestoreProviderResponse("alpha-pay")
	recovery := env.WaitForPaymentStatus(t, payment.ID, "AUTHORIZED", 15*time.Second)
	invariants := env.AssertFinancialInvariants(t)
	logChaosReport(t, Report{
		Experiment:    "TestHighLatencyExceedsDeadline",
		InjectedFault: "latencia de 2500ms en la respuesta de AUTHORIZE con deadline de 400ms",
		Invariants:    invariants,
		DetectionTime: detection,
		RecoveryTime:  recovery,
		Environment:   env.Environment(),
		Date:          time.Now().UTC(),
		Reproduced:    true,
	})
}

func TestOutOfOrderEvents(t *testing.T) {
	env := harness.Start(t, harness.Options{})
	var (
		mu     sync.Mutex
		counts = make(map[string]int)
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eventID := r.Header.Get("Nexo-Event-Id")
		mu.Lock()
		counts[eventID]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	endpointID := env.RegisterWebhookEndpoint(t, receiver.URL+"/hook", []string{"payment.authorized.v1", "payment.captured.v1"})
	payment := env.CreatePayment(t, 67890, "EUR", "chaos-out-of-order")
	status, authPayment, raw := env.AuthorizePayment(t, payment.ID, "chaos-order-auth-"+payment.ID)
	if status != http.StatusOK || authPayment.Status != "AUTHORIZED" {
		t.Fatalf("authorize status=%d payment=%+v body=%s", status, authPayment, raw)
	}
	status, captured, raw := env.CapturePayment(t, payment.ID)
	if status != http.StatusOK || captured.Status != "CAPTURED" {
		t.Fatalf("capture status=%d payment=%+v body=%s", status, captured, raw)
	}
	waitDeliveries(t, env, endpointID, 2, 20*time.Second)
	ledgerBefore := countCaptureEntries(timelineLedgerEntries(t, env, payment.ID))

	_, authorizedEnvelope := readKafkaEnvelope(t, env.KafkaBrokers, "nexo.payment.authorized.v1", payment.ID, "payment.authorized.v1")
	_, capturedEnvelope := readKafkaEnvelope(t, env.KafkaBrokers, "nexo.payment.captured.v1", payment.ID, "payment.captured.v1")

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	baseTime := time.Now().UTC().Add(-time.Minute)
	capturedEvent := chaosEnvelope{
		ID:            "evt_chaos_order_cap_" + suffix,
		TenantID:      env.TenantID,
		AggregateType: "payment",
		AggregateID:   payment.ID,
		Type:          "payment.captured.v1",
		Version:       "v1",
		Payload:       capturedEnvelope.Payload,
		OccurredAt:    baseTime.Add(time.Second),
	}
	authorizedEvent := chaosEnvelope{
		ID:            "evt_chaos_order_auth_" + suffix,
		TenantID:      env.TenantID,
		AggregateType: "payment",
		AggregateID:   payment.ID,
		Type:          "payment.authorized.v1",
		Version:       "v1",
		Payload:       authorizedEnvelope.Payload,
		OccurredAt:    baseTime,
	}
	capturedRaw, err := json.Marshal(capturedEvent)
	if err != nil {
		t.Fatalf("marshal captured event: %v", err)
	}
	authorizedRaw, err := json.Marshal(authorizedEvent)
	if err != nil {
		t.Fatalf("marshal authorized event: %v", err)
	}

	start := time.Now()
	publishKafkaMessage(t, env.KafkaBrokers, "nexo.payment.captured.v1", []byte(payment.ID), capturedRaw, capturedEvent.OccurredAt)
	waitForReceiverEvent(t, &mu, counts, capturedEvent.ID, 15*time.Second)
	publishKafkaMessage(t, env.KafkaBrokers, "nexo.payment.authorized.v1", []byte(payment.ID), authorizedRaw, authorizedEvent.OccurredAt)
	waitForReceiverEvent(t, &mu, counts, authorizedEvent.ID, 15*time.Second)
	convergence := time.Since(start)

	deliveries := waitDeliveries(t, env, endpointID, 4, 10*time.Second)
	seen := make(map[string]int)
	for _, delivery := range deliveries {
		if delivery.Status != "DELIVERED" {
			t.Fatalf("delivery %s status=%s, want DELIVERED", delivery.ID, delivery.Status)
		}
		seen[delivery.EventID]++
	}
	if len(seen) != 4 {
		t.Fatalf("unique delivered events = %d, want 4", len(seen))
	}
	for eventID, count := range seen {
		if count != 1 {
			t.Fatalf("event %s has %d deliveries, want 1", eventID, count)
		}
		mu.Lock()
		received := counts[eventID]
		mu.Unlock()
		if received != 1 {
			t.Fatalf("event %s delivered %d times to receiver, want 1", eventID, received)
		}
	}
	finalPayment := env.GetPayment(t, payment.ID)
	if finalPayment.Status != "CAPTURED" {
		t.Fatalf("payment status after out-of-order events = %s, want CAPTURED", finalPayment.Status)
	}
	ledgerAfter := countCaptureEntries(timelineLedgerEntries(t, env, payment.ID))
	if ledgerAfter != ledgerBefore || ledgerAfter != 1 {
		t.Fatalf("capture ledger entries before=%d after=%d, want 1", ledgerBefore, ledgerAfter)
	}
	invariants := env.AssertFinancialInvariants(t)
	logChaosReport(t, Report{
		Experiment:    "TestOutOfOrderEvents",
		InjectedFault: "eventos sinteticos de captura y autorizacion del mismo pago entregados en orden invertido",
		Invariants:    invariants,
		DetectionTime: convergence,
		RecoveryTime:  0,
		Environment:   env.Environment(),
		Date:          time.Now().UTC(),
		Reproduced:    true,
	})
}

func countCaptureEntries(entries []struct {
	ID         string `json:"id"`
	SourceType string `json:"source_type"`
}) int {
	count := 0
	for _, entry := range entries {
		if entry.SourceType == "capture" {
			count++
		}
	}
	return count
}

func waitForReceiverEvent(t *testing.T, mu *sync.Mutex, counts map[string]int, eventID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := counts[eventID]
		mu.Unlock()
		if count > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("receiver did not get event %s within %s", eventID, timeout)
}

func waitDeliveries(t *testing.T, env *harness.Env, endpointID string, want int, timeout time.Duration) []harness.Delivery {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var deliveries []harness.Delivery
	for time.Now().Before(deadline) {
		deliveries = env.ListDeliveries(t, endpointID)
		if len(deliveries) == want {
			allDelivered := true
			for _, delivery := range deliveries {
				if delivery.Status != "DELIVERED" {
					allDelivered = false
					break
				}
			}
			if allDelivered {
				return deliveries
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("deliveries = %+v, want %d DELIVERED within %s", deliveries, want, timeout)
	return nil
}

func readKafkaEnvelope(t *testing.T, brokers []string, topic, aggregateID, eventType string) (kafka.Message, chaosEnvelope) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for {
		message, err := reader.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("read topic %s: %v", topic, err)
		}
		var envelope chaosEnvelope
		if err := json.Unmarshal(message.Value, &envelope); err != nil {
			t.Fatalf("decode kafka envelope: %v", err)
		}
		if envelope.AggregateID == aggregateID && envelope.Type == eventType {
			return message, envelope
		}
	}
}

func publishKafkaMessage(t *testing.T, brokers []string, topic string, key, value []byte, at time.Time) {
	t.Helper()
	writer := &kafka.Writer{
		Addr:                   kafka.TCP(brokers...),
		Topic:                  topic,
		Balancer:               &kafka.Hash{},
		RequiredAcks:           kafka.RequireAll,
		AllowAutoTopicCreation: true,
		MaxAttempts:            1,
		BatchTimeout:           10 * time.Millisecond,
		WriteBackoffMin:        20 * time.Millisecond,
		WriteBackoffMax:        100 * time.Millisecond,
	}
	defer func() { _ = writer.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := writer.WriteMessages(ctx, kafka.Message{Key: key, Value: value, Time: at}); err != nil {
		t.Fatalf("publish kafka message to %s: %v", topic, err)
	}
}

func logChaosReport(t *testing.T, report Report) {
	t.Helper()
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("write chaos report: %v", err)
	}
	t.Logf("chaos report:\n%s", out.String())
}
