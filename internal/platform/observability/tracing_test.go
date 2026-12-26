package observability_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/providers"
)

type fakeGateway struct{}

func (fakeGateway) Authorize(context.Context, providers.AuthorizeRequest) (providers.OperationResult, error) {
	return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref-1"}, nil
}
func (fakeGateway) Capture(context.Context, providers.CaptureRequest) (providers.OperationResult, error) {
	return providers.OperationResult{Status: providers.StatusSucceeded}, nil
}
func (fakeGateway) Cancel(context.Context, providers.CancelRequest) (providers.OperationResult, error) {
	return providers.OperationResult{Status: providers.StatusSucceeded}, nil
}
func (fakeGateway) Refund(context.Context, providers.RefundRequest) (providers.OperationResult, error) {
	return providers.OperationResult{Status: providers.StatusSucceeded}, nil
}
func (fakeGateway) GetStatus(context.Context, providers.StatusRequest) (providers.OperationResult, error) {
	return providers.OperationResult{Status: providers.StatusSucceeded}, nil
}
func (fakeGateway) Capabilities(context.Context) (providers.Capabilities, error) {
	return providers.Capabilities{ProviderID: "stub"}, nil
}

type fakeLedger struct{}

func (fakeLedger) RecordCapture(context.Context, ledgerapplication.RecordCaptureCommand) (ledgerdomain.JournalEntry, error) {
	return ledgerdomain.JournalEntry{ID: "entry-1"}, nil
}
func (fakeLedger) RecordRefund(context.Context, ledgerapplication.RecordRefundCommand) (ledgerdomain.JournalEntry, error) {
	return ledgerdomain.JournalEntry{ID: "entry-2"}, nil
}
func (fakeLedger) PostedCaptureFee(context.Context, string, string, string) (ledgerdomain.Money, error) {
	return ledgerdomain.Money{}, nil
}

func TestTraceCoversHTTPProviderAndLedger(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	shutdown, err := observability.Setup(context.Background(), observability.Config{
		ServiceName:   "observability-test",
		TraceExporter: exporter,
	})
	if err != nil {
		t.Fatalf("setup observability: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	gateway := observability.NewGateway(fakeGateway{})
	ledger := observability.NewLedgerPoster(fakeLedger{})
	r := chi.NewRouter()
	r.Use(observability.HTTPMiddleware)
	r.Post("/payments/{id}/authorize", func(w http.ResponseWriter, req *http.Request) {
		paymentID := chi.URLParam(req, "id")
		if _, err := gateway.Authorize(req.Context(), providers.AuthorizeRequest{
			ProviderID: "stub", PaymentID: paymentID, IdempotencyKey: "key-1",
		}); err != nil {
			t.Errorf("authorize: %v", err)
		}
		if _, err := ledger.RecordCapture(req.Context(), ledgerapplication.RecordCaptureCommand{
			TenantID: "ten_1", PaymentID: paymentID, ProviderID: "stub",
		}); err != nil {
			t.Errorf("record capture: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/payments/pay_123/authorize", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	spans := exporter.GetSpans()
	if len(spans) < 3 {
		t.Fatalf("spans = %d, want at least HTTP, provider and ledger: %+v", len(spans), spans)
	}
	names := map[string]tracetest.SpanStub{}
	for _, span := range spans {
		names[span.Name] = span
	}
	httpSpan, ok := names["POST /payments/{id}/authorize"]
	if !ok {
		t.Fatalf("missing HTTP span, got %v", keys(names))
	}
	providerSpan, ok := names["provider.authorize"]
	if !ok {
		t.Fatalf("missing provider span, got %v", keys(names))
	}
	ledgerSpan, ok := names["ledger.record_capture"]
	if !ok {
		t.Fatalf("missing ledger span, got %v", keys(names))
	}
	traceID := httpSpan.SpanContext.TraceID()
	if traceID.String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("HTTP trace id = %s, want propagated remote trace", traceID)
	}
	for _, span := range []tracetest.SpanStub{providerSpan, ledgerSpan} {
		if span.SpanContext.TraceID() != traceID {
			t.Fatalf("span %s trace id = %s, want %s", span.Name, span.SpanContext.TraceID(), traceID)
		}
		if span.Parent.SpanID() != httpSpan.SpanContext.SpanID() {
			t.Fatalf("span %s parent = %s, want HTTP span %s", span.Name, span.Parent.SpanID(), httpSpan.SpanContext.SpanID())
		}
	}
	if got := spanAttr(httpSpan, "tenant_id"); got != "" {
		t.Fatalf("HTTP span tenant_id = %q before authentication, want empty", got)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestTraceContextPropagatesThroughEvent(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	shutdown, err := observability.Setup(context.Background(), observability.Config{
		ServiceName:   "observability-test",
		TraceExporter: exporter,
	})
	if err != nil {
		t.Fatalf("setup observability: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	ctx, producer := observability.Tracer("test").Start(context.Background(), "request.publish")
	traceParent := observability.TraceParent(ctx)
	if traceParent == "" {
		t.Fatal("traceparent was not injected")
	}
	producer.End()

	consumerCtx := observability.ExtractTraceParent(context.Background(), traceParent)
	_, consumer := observability.Tracer("test").Start(consumerCtx, "event.consume")
	consumer.End()

	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	var producerSpan, consumerSpan tracetest.SpanStub
	for _, span := range spans {
		switch span.Name {
		case "request.publish":
			producerSpan = span
		case "event.consume":
			consumerSpan = span
		}
	}
	if producerSpan.SpanContext.TraceID() != consumerSpan.SpanContext.TraceID() {
		t.Fatalf("trace ids differ: producer=%s consumer=%s", producerSpan.SpanContext.TraceID(), consumerSpan.SpanContext.TraceID())
	}
	if consumerSpan.Parent.SpanID() != producerSpan.SpanContext.SpanID() {
		t.Fatalf("consumer parent = %s, want producer span %s", consumerSpan.Parent.SpanID(), producerSpan.SpanContext.SpanID())
	}
}

func TestSetupExportsPrometheusMetricNames(t *testing.T) {
	shutdown, err := observability.Setup(context.Background(), observability.Config{ServiceName: "metrics-test"})
	if err != nil {
		t.Fatalf("setup observability: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	ctx := context.Background()
	observability.Instruments().RecordHTTP(ctx, http.MethodPost, "/v1/payments", http.StatusCreated, 10*time.Millisecond)
	observability.Instruments().RecordHTTP(ctx, http.MethodPost, "/v1/payments/{id}/authorize", http.StatusAccepted, 20*time.Millisecond)
	observability.Instruments().RecordProvider(ctx, "alpha-pay", "AUTHORIZE", "SUCCEEDED", "", 30*time.Millisecond)
	observability.Instruments().RecordInternal(ctx, "ledger.record_capture", "success", 5*time.Millisecond)

	text, err := observability.MetricsText()
	if err != nil {
		t.Fatalf("metrics text: %v", err)
	}
	for _, metric := range []string{
		"nexo_http_requests_total",
		"nexo_http_request_duration_seconds",
		"nexo_provider_requests_total",
		"nexo_provider_request_duration_seconds",
		"nexo_async_operations_total",
		"nexo_internal_operation_duration_seconds",
	} {
		if !strings.Contains(text, metric) {
			t.Errorf("metrics output missing %s:\n%s", metric, text)
		}
	}
	for _, forbidden := range []string{"pay_123", "ten_1", "merchant"} {
		if strings.Contains(text, `="`+forbidden) {
			t.Errorf("metrics output contains high-cardinality label %q:\n%s", forbidden, text)
		}
	}
}

func keys(m map[string]tracetest.SpanStub) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	return out
}

func spanAttr(span tracetest.SpanStub, key string) string {
	for _, attr := range span.Attributes {
		if attr.Key == attribute.Key(key) {
			return attr.Value.AsString()
		}
	}
	return ""
}
