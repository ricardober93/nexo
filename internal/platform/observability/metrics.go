package observability

import (
	"context"
	runtimemetrics "runtime/metrics"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
)

var (
	httpBuckets     = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	providerBuckets = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
)

// Metrics is the low-cardinality instrumentation used by the adapters.
type Metrics struct {
	meter            metric.Meter
	httpRequests     metric.Int64Counter
	httpDuration     metric.Float64Histogram
	providerRequests metric.Int64Counter
	providerDuration metric.Float64Histogram
	asyncOperations  metric.Int64Counter
	internalDuration metric.Float64Histogram
}

func newMetrics(meter metric.Meter) (*Metrics, error) {
	httpRequests, err := meter.Int64Counter("nexo_http_requests",
		metric.WithDescription("HTTP requests by method, route and status"))
	if err != nil {
		return nil, err
	}
	httpDuration, err := meter.Float64Histogram("nexo_http_request_duration_seconds",
		metric.WithDescription("HTTP request duration in seconds"),
		metric.WithExplicitBucketBoundaries(httpBuckets...))
	if err != nil {
		return nil, err
	}
	providerRequests, err := meter.Int64Counter("nexo_provider_requests",
		metric.WithDescription("Provider calls by provider, operation, outcome and error class"))
	if err != nil {
		return nil, err
	}
	providerDuration, err := meter.Float64Histogram("nexo_provider_request_duration_seconds",
		metric.WithDescription("External provider call duration in seconds"),
		metric.WithExplicitBucketBoundaries(providerBuckets...))
	if err != nil {
		return nil, err
	}
	asyncOperations, err := meter.Int64Counter("nexo_async_operations",
		metric.WithDescription("Operations that finish asynchronously"))
	if err != nil {
		return nil, err
	}
	internalDuration, err := meter.Float64Histogram("nexo_internal_operation_duration_seconds",
		metric.WithDescription("Internal processing duration in seconds"),
		metric.WithExplicitBucketBoundaries(httpBuckets...))
	if err != nil {
		return nil, err
	}
	return &Metrics{
		meter:            meter,
		httpRequests:     httpRequests,
		httpDuration:     httpDuration,
		providerRequests: providerRequests,
		providerDuration: providerDuration,
		asyncOperations:  asyncOperations,
		internalDuration: internalDuration,
	}, nil
}

// Instruments returns the process-wide recorders, or a no-op set when Setup
// was not called.
func Instruments() *Metrics {
	if state := current.Load(); state != nil && state.metrics != nil {
		return state.metrics
	}
	fallback.Do(func() {
		noop, _ = newMetrics(metricnoop.NewMeterProvider().Meter("nexo"))
	})
	return noop
}

// RecordHTTP records one HTTP request with low-cardinality labels.
func (m *Metrics) RecordHTTP(ctx context.Context, method, route string, status int, duration time.Duration) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("method", method),
		attribute.String("route", route),
		attribute.Int("status", status),
	)
	m.httpRequests.Add(ctx, 1, attrs)
	m.httpDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("method", method),
		attribute.String("route", route),
	))
	if status == 202 {
		m.asyncOperations.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "accepted")))
	}
}

// RecordProvider records one provider call and its external latency.
func (m *Metrics) RecordProvider(ctx context.Context, providerID, operation, outcome, errorClass string, duration time.Duration) {
	if m == nil {
		return
	}
	m.providerRequests.Add(ctx, 1, metric.WithAttributes(
		attribute.String("provider", providerID),
		attribute.String("operation", operation),
		attribute.String("outcome", outcome),
		attribute.String("error_class", errorClass),
	))
	m.providerDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("provider", providerID),
		attribute.String("operation", operation),
	))
}

// RecordInternal records internal processing latency separately from external
// provider latency.
func (m *Metrics) RecordInternal(ctx context.Context, operation, outcome string, duration time.Duration) {
	if m == nil {
		return
	}
	m.internalDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("operation", operation),
		attribute.String("outcome", outcome),
	))
}

// RegisterDatabaseMetrics installs observable gauges backed by PostgreSQL for
// financial status, outbox backlog and open reconciliation discrepancies.
func RegisterDatabaseMetrics(pool *pgxpool.Pool) error {
	if pool == nil {
		return nil
	}
	state := current.Load()
	if state == nil || state.metrics == nil {
		return nil
	}
	meter := state.providers.Meter("nexo/db")
	outboxPending, err := meter.Int64ObservableGauge("nexo_outbox_pending_events",
		metric.WithDescription("Pending outbox events"))
	if err != nil {
		return err
	}
	outboxOldest, err := meter.Float64ObservableGauge("nexo_outbox_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest pending outbox event"))
	if err != nil {
		return err
	}
	paymentsStatus, err := meter.Int64ObservableGauge("nexo_payments_status_total",
		metric.WithDescription("Current payments by status"))
	if err != nil {
		return err
	}
	unknownPayments, err := meter.Int64ObservableGauge("nexo_unknown_payments_total",
		metric.WithDescription("UNKNOWN payment attempts by provider"))
	if err != nil {
		return err
	}
	discrepancies, err := meter.Int64ObservableGauge("nexo_reconciliation_discrepancies_open",
		metric.WithDescription("Open reconciliation discrepancies by provider and type"))
	if err != nil {
		return err
	}
	processCPU, err := meter.Float64ObservableCounter("nexo_process_cpu_seconds",
		metric.WithDescription("Go process CPU seconds consumed by the service"))
	if err != nil {
		return err
	}
	processMemory, err := meter.Int64ObservableGauge("nexo_process_memory_bytes",
		metric.WithDescription("Go process memory bytes in use"))
	if err != nil {
		return err
	}
	processGC, err := meter.Float64ObservableCounter("nexo_process_gc_cycles",
		metric.WithDescription("Completed Go garbage collection cycles"))
	if err != nil {
		return err
	}
	processGoroutines, err := meter.Int64ObservableGauge("nexo_process_goroutines",
		metric.WithDescription("Current Go goroutines"))
	if err != nil {
		return err
	}
	dbConnections, err := meter.Int64ObservableGauge("nexo_db_connections",
		metric.WithDescription("PostgreSQL pool connections by state"))
	if err != nil {
		return err
	}
	dbAcquires, err := meter.Int64ObservableCounter("nexo_db_connection_acquires",
		metric.WithDescription("Cumulative PostgreSQL pool acquires"))
	if err != nil {
		return err
	}
	_, err = meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		cpuTotal, okTotal := readRuntimeFloat("/cpu/classes/total:cpu-seconds")
		cpuIdle, okIdle := readRuntimeFloat("/cpu/classes/idle:cpu-seconds")
		if okTotal && okIdle && cpuTotal >= cpuIdle {
			observer.ObserveFloat64(processCPU, cpuTotal-cpuIdle)
		}
		if memory, ok := readRuntimeFloat("/memory/classes/total:bytes"); ok {
			observer.ObserveInt64(processMemory, int64(memory))
		}
		if cycles, ok := readRuntimeFloat("/gc/cycles/total:gc-cycles"); ok {
			observer.ObserveFloat64(processGC, cycles)
		}
		if goroutines, ok := readRuntimeFloat("/sched/goroutines:goroutines"); ok {
			observer.ObserveInt64(processGoroutines, int64(goroutines))
		}
		stats := pool.Stat()
		for state, value := range map[string]int64{
			"total":    int64(stats.TotalConns()),
			"acquired": int64(stats.AcquiredConns()),
			"idle":     int64(stats.IdleConns()),
			"max":      int64(stats.MaxConns()),
			"creating": int64(stats.ConstructingConns()),
		} {
			observer.ObserveInt64(dbConnections, value, metric.WithAttributes(attribute.String("state", state)))
		}
		observer.ObserveInt64(dbAcquires, stats.AcquireCount())
		qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()

		var pending int64
		var oldest float64
		if err := pool.QueryRow(qctx, `
			SELECT count(*),
			       COALESCE(EXTRACT(EPOCH FROM (now() - MIN(created_at))), 0)::float8
			FROM platform_outbox
			WHERE published_at IS NULL`).Scan(&pending, &oldest); err == nil {
			observer.ObserveInt64(outboxPending, pending)
			observer.ObserveFloat64(outboxOldest, oldest)
		}

		if rows, err := pool.Query(qctx, `
			SELECT status, count(*)::bigint
			FROM payments_payment_intents
			GROUP BY status`); err == nil {
			for rows.Next() {
				var status string
				var count int64
				if err := rows.Scan(&status, &count); err == nil {
					observer.ObserveInt64(paymentsStatus, count, metric.WithAttributes(attribute.String("status", status)))
				}
			}
			rows.Close()
		}

		if rows, err := pool.Query(qctx, `
			SELECT provider_id, count(*)::bigint
			FROM payments_attempts
			WHERE status = 'UNKNOWN'
			GROUP BY provider_id`); err == nil {
			for rows.Next() {
				var providerID string
				var count int64
				if err := rows.Scan(&providerID, &count); err == nil {
					observer.ObserveInt64(unknownPayments, count, metric.WithAttributes(attribute.String("provider", providerID)))
				}
			}
			rows.Close()
		}

		if rows, err := pool.Query(qctx, `
			SELECT provider_id, type, count(*)::bigint
			FROM reconciliation_discrepancies
			WHERE status = 'OPEN'
			GROUP BY provider_id, type`); err == nil {
			for rows.Next() {
				var providerID, discrepancyType string
				var count int64
				if err := rows.Scan(&providerID, &discrepancyType, &count); err == nil {
					observer.ObserveInt64(discrepancies, count, metric.WithAttributes(
						attribute.String("provider", providerID),
						attribute.String("type", discrepancyType),
					))
				}
			}
			rows.Close()
		}
		return nil
	}, outboxPending, outboxOldest, paymentsStatus, unknownPayments, discrepancies,
		processCPU, processMemory, processGC, processGoroutines, dbConnections, dbAcquires)
	return err
}

func readRuntimeFloat(name string) (float64, bool) {
	sample := []runtimemetrics.Sample{{Name: name}}
	runtimemetrics.Read(sample)
	if sample[0].Value.Kind() == runtimemetrics.KindBad {
		return 0, false
	}
	switch sample[0].Value.Kind() {
	case runtimemetrics.KindFloat64:
		return sample[0].Value.Float64(), true
	case runtimemetrics.KindUint64:
		return float64(sample[0].Value.Uint64()), true
	default:
		return 0, false
	}
}
