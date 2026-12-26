package observability

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	promclient "github.com/prometheus/client_golang/prometheus"
	common "github.com/prometheus/common/expfmt"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Config configures the OpenTelemetry instrumentation of a service.
type Config struct {
	ServiceName string
	// OTLPEndpoint is an optional collector endpoint such as
	// "http://localhost:4318". When empty traces are not exported.
	OTLPEndpoint string
	// TraceExporter and MetricReader let tests inject in-memory exporters.
	TraceExporter sdktrace.SpanExporter
	MetricReader  metric.Reader
}

type runtimeState struct {
	metrics   *Metrics
	registry  *promclient.Registry
	shutdown  func(context.Context) error
	providers *metric.MeterProvider
}

var (
	current  atomic.Pointer[runtimeState]
	fallback sync.Once
	noop     *Metrics
)

// Setup configures the global OpenTelemetry tracer and meter providers,
// W3C trace propagation and the Prometheus exposition registry. The returned
// function flushes and shuts down the providers.
func Setup(ctx context.Context, cfg Config) (func(context.Context) error, error) {
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = "nexo"
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", serviceName),
		attribute.String("telemetry.sdk.language", "go"),
	)

	traceOpts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	var shutdowns []func(context.Context) error
	if cfg.TraceExporter != nil {
		traceOpts = append(traceOpts, sdktrace.WithSyncer(cfg.TraceExporter))
	} else if strings.TrimSpace(cfg.OTLPEndpoint) != "" {
		exporter, err := newOTLPTraceExporter(ctx, cfg.OTLPEndpoint)
		if err != nil {
			return nil, fmt.Errorf("observability: create OTLP trace exporter: %w", err)
		}
		traceOpts = append(traceOpts, sdktrace.WithBatcher(exporter))
		shutdowns = append(shutdowns, exporter.Shutdown)
	}
	tracerProvider := sdktrace.NewTracerProvider(traceOpts...)
	shutdowns = append([]func(context.Context) error{tracerProvider.Shutdown}, shutdowns...)
	otel.SetTracerProvider(tracerProvider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))

	registry := promclient.NewRegistry()
	metricOpts := []metric.Option{metric.WithResource(res)}
	if cfg.MetricReader != nil {
		metricOpts = append(metricOpts, metric.WithReader(cfg.MetricReader))
	} else {
		promExporter, err := otelprom.New(otelprom.WithRegisterer(registry), otelprom.WithoutScopeInfo(), otelprom.WithoutTargetInfo())
		if err != nil {
			_ = tracerProvider.Shutdown(context.Background())
			return nil, fmt.Errorf("observability: create prometheus exporter: %w", err)
		}
		metricOpts = append(metricOpts, metric.WithReader(promExporter))
	}
	if strings.TrimSpace(cfg.OTLPEndpoint) != "" && cfg.MetricReader == nil {
		metricExporter, err := newOTLPMetricExporter(ctx, cfg.OTLPEndpoint)
		if err != nil {
			_ = tracerProvider.Shutdown(context.Background())
			return nil, fmt.Errorf("observability: create OTLP metric exporter: %w", err)
		}
		metricOpts = append(metricOpts, metric.WithReader(metric.NewPeriodicReader(metricExporter, metric.WithInterval(10*time.Second))))
	}
	meterProvider := metric.NewMeterProvider(metricOpts...)
	shutdowns = append([]func(context.Context) error{meterProvider.Shutdown}, shutdowns...)
	otel.SetMeterProvider(meterProvider)

	metrics, err := newMetrics(meterProvider.Meter("nexo"))
	if err != nil {
		_ = tracerProvider.Shutdown(context.Background())
		_ = meterProvider.Shutdown(context.Background())
		return nil, fmt.Errorf("observability: create metrics: %w", err)
	}
	state := &runtimeState{metrics: metrics, registry: registry, providers: meterProvider}
	state.shutdown = func(ctx context.Context) error {
		var errs []error
		for _, fn := range shutdowns {
			if fn != nil {
				if err := fn(ctx); err != nil {
					errs = append(errs, err)
				}
			}
		}
		return errors.Join(errs...)
	}
	current.Store(state)
	return state.shutdown, nil
}

func newOTLPTraceExporter(ctx context.Context, endpoint string) (sdktrace.SpanExporter, error) {
	host, insecure, err := parseOTLPEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(host), otlptracehttp.WithTimeout(5 * time.Second)}
	if insecure {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	return otlptracehttp.New(ctx, opts...)
}

func newOTLPMetricExporter(ctx context.Context, endpoint string) (metric.Exporter, error) {
	host, insecure, err := parseOTLPEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	opts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(host), otlpmetrichttp.WithTimeout(5 * time.Second)}
	if insecure {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}
	return otlpmetrichttp.New(ctx, opts...)
}

func parseOTLPEndpoint(endpoint string) (host string, insecure bool, err error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return "", false, errors.New("empty endpoint")
	}
	if strings.HasPrefix(endpoint, "http://") {
		return strings.TrimPrefix(endpoint, "http://"), true, nil
	}
	if strings.HasPrefix(endpoint, "https://") {
		return strings.TrimPrefix(endpoint, "https://"), false, nil
	}
	return endpoint, true, nil
}

// MetricsHandler writes the Prometheus exposition text, including the legacy
// custom metrics from the API when provided by the caller.
func MetricsText() (string, error) {
	state := current.Load()
	if state == nil || state.registry == nil {
		return "", nil
	}
	families, err := state.registry.Gather()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	encoder := common.NewEncoder(&buf, common.NewFormat(common.TypeTextPlain))
	for _, family := range families {
		if err := encoder.Encode(family); err != nil {
			return "", err
		}
	}
	return buf.String(), nil
}

// Tracer returns a named tracer from the configured global provider.
func Tracer(name string) trace.Tracer {
	return otel.Tracer(name)
}

// StartSpan starts a span with the given name and attributes.
func StartSpan(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	return Tracer("nexo").Start(ctx, name, opts...)
}

// TraceParent returns the W3C traceparent header value of the active span, or
// an empty string when there is no sampled span in the context.
func TraceParent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	return carrier["traceparent"]
}

// ExtractTraceParent restores the remote span context from a traceparent
// header value.
func ExtractTraceParent(ctx context.Context, traceParent string) context.Context {
	if strings.TrimSpace(traceParent) == "" {
		return ctx
	}
	carrier := propagation.MapCarrier{"traceparent": traceParent}
	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}
