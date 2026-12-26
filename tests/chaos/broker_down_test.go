//go:build chaos

package chaos

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

func TestKafkaDownNoEventLoss(t *testing.T) {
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
	env.StopKafka(t)

	const paymentsCount = 2
	paymentIDs := make([]string, 0, paymentsCount)
	for i := 0; i < paymentsCount; i++ {
		payment := env.CreatePayment(t, int64(30000+i), "EUR", "chaos-kafka-down-"+time.Now().Format("150405.000"))
		status, authPayment, raw := env.AuthorizePayment(t, payment.ID, "chaos-kafka-auth-"+payment.ID)
		if status != http.StatusOK || authPayment.Status != "AUTHORIZED" {
			t.Fatalf("authorize during kafka outage status=%d payment=%+v body=%s", status, authPayment, raw)
		}
		status, captured, raw := env.CapturePayment(t, payment.ID)
		if status != http.StatusOK || captured.Status != "CAPTURED" {
			t.Fatalf("capture during kafka outage status=%d payment=%+v body=%s", status, captured, raw)
		}
		paymentIDs = append(paymentIDs, payment.ID)
	}
	if got := env.ListDeliveries(t, endpointID); len(got) != 0 {
		t.Fatalf("deliveries while kafka down = %d, want 0", len(got))
	}

	recoveryStart := time.Now()
	env.StartKafka(t)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		received := len(counts)
		mu.Unlock()
		if received == paymentsCount {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	mu.Lock()
	if len(counts) != paymentsCount {
		mu.Unlock()
		t.Fatalf("webhook deliveries after kafka recovery = %d, want %d", len(counts), paymentsCount)
	}
	for eventID, count := range counts {
		if count != 1 {
			mu.Unlock()
			t.Fatalf("event %s delivered %d times, want 1", eventID, count)
		}
	}
	mu.Unlock()

	var deliveries []harness.Delivery
	for time.Now().Before(deadline) {
		deliveries = env.ListDeliveries(t, endpointID)
		allDelivered := len(deliveries) == paymentsCount
		for _, delivery := range deliveries {
			if delivery.Status != "DELIVERED" {
				allDelivered = false
			}
		}
		if allDelivered {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(deliveries) != paymentsCount {
		t.Fatalf("delivery rows = %d, want %d", len(deliveries), paymentsCount)
	}
	expectedEvents := make(map[string]bool, paymentsCount)
	for _, delivery := range deliveries {
		if delivery.Status != "DELIVERED" {
			t.Fatalf("delivery %s status=%s, want DELIVERED", delivery.ID, delivery.Status)
		}
		expectedEvents[delivery.EventID] = true
	}
	if len(expectedEvents) != paymentsCount {
		t.Fatalf("unique delivered events = %d, want %d", len(expectedEvents), paymentsCount)
	}

	readContext, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:     env.KafkaBrokers,
		Topic:       "nexo.payment.captured.v1",
		Partition:   0,
		StartOffset: kafka.FirstOffset,
		MinBytes:    1,
		MaxBytes:    1 << 20,
	})
	defer func() { _ = reader.Close() }()
	found := make(map[string]bool)
	for len(found) < paymentsCount {
		message, err := reader.ReadMessage(readContext)
		if err != nil {
			t.Fatalf("read captured topic: %v (found %d, want %d)", err, len(found), paymentsCount)
		}
		var envelope struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(message.Value, &envelope); err != nil {
			t.Fatalf("decode kafka envelope: %v", err)
		}
		if expectedEvents[envelope.ID] {
			found[envelope.ID] = true
		}
	}
	recovery := time.Since(recoveryStart)
	t.Logf("kafka outage: payments=%d published_events=%d webhook_deliveries=%d", len(paymentIDs), len(found), len(deliveries))
	invariants := env.AssertFinancialInvariants(t)
	logChaosReport(t, Report{
		Experiment:    "TestKafkaDownNoEventLoss",
		InjectedFault: "proxy Toxiproxy de Kafka deshabilitado durante la captura de dos pagos",
		Invariants:    invariants,
		DetectionTime: 0,
		RecoveryTime:  recovery,
		Environment:   env.Environment(),
		Date:          time.Now().UTC(),
		Reproduced:    true,
	})
}

func TestWebhookWorkerRestart(t *testing.T) {
	env := harness.Start(t, harness.Options{})
	var (
		mu           sync.Mutex
		attempts     = make(map[string]int)
		successes    = make(map[string]int)
		allowSuccess bool
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eventID := r.Header.Get("Nexo-Event-Id")
		mu.Lock()
		attempts[eventID]++
		success := allowSuccess
		if success {
			successes[eventID]++
		}
		mu.Unlock()
		if !success {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	endpointID := env.RegisterWebhookEndpoint(t, receiver.URL+"/hook", []string{"payment.captured.v1"})
	payment := env.CreatePayment(t, 34567, "EUR", "chaos-webhook-restart")
	status, authPayment, raw := env.AuthorizePayment(t, payment.ID, "chaos-webhook-auth-"+payment.ID)
	if status != http.StatusOK || authPayment.Status != "AUTHORIZED" {
		t.Fatalf("authorize status=%d payment=%+v body=%s", status, authPayment, raw)
	}
	captureStart := time.Now()
	status, captured, raw := env.CapturePayment(t, payment.ID)
	if status != http.StatusOK || captured.Status != "CAPTURED" {
		t.Fatalf("capture status=%d payment=%+v body=%s", status, captured, raw)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		total := 0
		for _, count := range attempts {
			total += count
		}
		mu.Unlock()
		if total > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	detection := time.Since(captureStart)
	mu.Lock()
	totalAttempts := 0
	for _, count := range attempts {
		totalAttempts += count
	}
	mu.Unlock()
	if totalAttempts == 0 {
		t.Fatal("webhook worker did not attempt delivery before restart")
	}

	env.RestartWorker(t, "worker")
	mu.Lock()
	allowSuccess = true
	mu.Unlock()
	recoveryStart := time.Now()

	for time.Now().Before(deadline) {
		mu.Lock()
		succeeded := len(successes) == 1
		mu.Unlock()
		deliveries := env.ListDeliveries(t, endpointID)
		if succeeded && len(deliveries) == 1 && deliveries[0].Status == "DELIVERED" {
			mu.Lock()
			var eventID string
			var attemptCount int
			for id := range attempts {
				eventID = id
				attemptCount = attempts[id]
			}
			successCount := successes[eventID]
			mu.Unlock()
			if attemptCount < 2 {
				t.Fatalf("delivery attempts = %d, want >=2 across restart", attemptCount)
			}
			if successCount != 1 {
				t.Fatalf("successful deliveries = %d, want 1", successCount)
			}
			if deliveries[0].EventID != eventID {
				t.Fatalf("delivered event id = %s, want %s", deliveries[0].EventID, eventID)
			}
			t.Logf("webhook worker restart: attempts=%d deliveries=1 status=DELIVERED", attemptCount)
			invariants := env.AssertFinancialInvariants(t)
			logChaosReport(t, Report{
				Experiment:    "TestWebhookWorkerRestart",
				InjectedFault: "worker de webhooks detenido y reiniciado mientras la primera entrega fallaba",
				Invariants:    invariants,
				DetectionTime: detection,
				RecoveryTime:  time.Since(recoveryStart),
				Environment:   env.Environment(),
				Date:          time.Now().UTC(),
				Reproduced:    true,
			})
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("webhook delivery did not complete after worker restart")
}
