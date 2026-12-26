// Command worker is the background jobs composition root of Nexo.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	ledgerpostgres "github.com/ricardober93/nexo/internal/ledger/adapters/postgres"
	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	paymenthttp "github.com/ricardober93/nexo/internal/payments/adapters/http"
	paymentpostgres "github.com/ricardober93/nexo/internal/payments/adapters/postgres"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/platform/clock"
	"github.com/ricardober93/nexo/internal/platform/config"
	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/inbox"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/outbox"
	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/platform/resilience"
	"github.com/ricardober93/nexo/internal/providers"
	"github.com/ricardober93/nexo/internal/providers/adapters/stub"
	reconciliationidentity "github.com/ricardober93/nexo/internal/reconciliation/adapters/identity"
	reconciliationpayments "github.com/ricardober93/nexo/internal/reconciliation/adapters/payments"
	reconciliationpostgres "github.com/ricardober93/nexo/internal/reconciliation/adapters/postgres"
	reconciliationstatement "github.com/ricardober93/nexo/internal/reconciliation/adapters/statement"
	reconciliationapplication "github.com/ricardober93/nexo/internal/reconciliation/application"
	webhookcrypto "github.com/ricardober93/nexo/internal/webhooks/adapters/crypto"
	webhookclient "github.com/ricardober93/nexo/internal/webhooks/adapters/httpclient"
	webhookidentity "github.com/ricardober93/nexo/internal/webhooks/adapters/identity"
	webhookpostgres "github.com/ricardober93/nexo/internal/webhooks/adapters/postgres"
	webhookapplication "github.com/ricardober93/nexo/internal/webhooks/application"
	"github.com/ricardober93/nexo/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	logger := httpserver.NewLogger(cfg.LogLevel, "nexo-worker")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownObservability, err := observability.Setup(ctx, observability.Config{
		ServiceName:  "nexo-worker",
		OTLPEndpoint: cfg.OTLPEndpoint,
	})
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownObservability(shutdownCtx); err != nil {
			logger.Warn("observability_shutdown_failed", "error", err)
		}
	}()

	pool, err := postgres.WaitForPool(ctx, cfg.DatabaseURL, 30*time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := observability.RegisterDatabaseMetrics(pool); err != nil {
		logger.Warn("observability_db_metrics_failed", "error", err)
	}

	if cfg.AutoMigrate {
		if err := migrations.Up(ctx, cfg.DatabaseURL); err != nil {
			return err
		}
	}

	gateway, err := buildGateway(cfg)
	if err != nil {
		return err
	}
	gateway = observability.NewGateway(gateway)
	ledgerService, err := ledgerapplication.NewLedgerService(ledgerapplication.Dependencies{
		Accounts:   ledgerpostgres.NewAccountRepository(pool),
		Entries:    ledgerpostgres.NewEntryRepository(pool),
		UnitOfWork: postgres.NewUnitOfWork(pool),
		Clock:      clock.System{},
		IDs:        idgen.UUIDv7{},
	})
	if err != nil {
		return err
	}
	feeSchedule, err := buildFeeSchedule(cfg)
	if err != nil {
		return err
	}
	metrics := application.NewIdempotencyMetrics()
	recovery, err := application.NewRecoveryService(application.RecoveryDependencies{
		Idempotency:        paymentpostgres.NewIdempotencyStore(pool),
		ProviderOperations: paymentpostgres.NewProviderOperationRepository(pool),
		Payments:           paymentpostgres.NewPaymentRepository(pool),
		Attempts:           paymentpostgres.NewAttemptRepository(pool),
		History:            paymentpostgres.NewHistoryRepository(pool),
		Refunds:            paymentpostgres.NewRefundRepository(pool),
		Events:             outbox.NewPublisher(pool),
		Gateway:            gateway,
		UnitOfWork:         postgres.NewUnitOfWork(pool),
		Clock:              clock.System{},
		IDs:                idgen.UUIDv7{},
		Presenter:          paymenthttp.Presenter{},
		Ledger:             observability.NewLedgerPoster(ledgerService),
		Fees:               feeSchedule,
		OwnerID:            fmt.Sprintf("%s-worker-%d", cfg.InstanceID, os.Getpid()),
		LeaseTTL:           cfg.RecoveryLease,
		RetryDelay:         cfg.RecoveryRetryDelay,
		Metrics:            metrics,
	})
	if err != nil {
		return err
	}

	statementClient, ok := gateway.(providers.StatementClient)
	if !ok {
		return fmt.Errorf("reconciliation: gateway does not implement StatementClient")
	}
	defaultProviderID := cfg.DefaultProviderID
	if defaultProviderID == "" {
		if strings.TrimSpace(cfg.ProvidersJSON) != "" {
			configs, parseErr := providers.ParseProviderConfigs(cfg.ProvidersJSON)
			if parseErr != nil {
				return parseErr
			}
			if len(configs) > 0 {
				defaultProviderID = configs[0].ID
			}
		}
		if defaultProviderID == "" {
			defaultProviderID = "stub"
		}
	}
	paymentService, err := application.NewPaymentService(application.Dependencies{
		Payments:           paymentpostgres.NewPaymentRepository(pool),
		Attempts:           paymentpostgres.NewAttemptRepository(pool),
		History:            paymentpostgres.NewHistoryRepository(pool),
		Merchants:          identitypostgres.NewMerchantDirectory(pool),
		UnitOfWork:         postgres.NewUnitOfWork(pool),
		Clock:              clock.System{},
		IDs:                idgen.UUIDv7{},
		Gateway:            gateway,
		DefaultProviderID:  defaultProviderID,
		Idempotency:        paymentpostgres.NewIdempotencyStore(pool),
		ProviderOperations: paymentpostgres.NewProviderOperationRepository(pool),
		Refunds:            paymentpostgres.NewRefundRepository(pool),
		Events:             outbox.NewPublisher(pool),
		Presenter:          paymenthttp.Presenter{},
		Ledger:             observability.NewLedgerPoster(ledgerService),
		Fees:               feeSchedule,
		Reconciliation:     paymentpostgres.NewReconciliationRepository(pool),
	})
	if err != nil {
		return err
	}
	reconciliationService, err := reconciliationapplication.NewReconciliationService(reconciliationapplication.Dependencies{
		Runs:          reconciliationpostgres.NewRepository(pool),
		Discrepancies: reconciliationpostgres.NewRepository(pool),
		ExternalOps:   reconciliationpostgres.NewRepository(pool),
		InternalOps:   reconciliationpayments.NewSource(paymentService),
		Statements:    reconciliationstatement.NewSource(statementClient),
		Resolver:      reconciliationpayments.NewResolver(paymentService),
		Audit:         reconciliationidentity.NewAuditRecorder(identitypostgres.NewAuditRecorder(pool)),
		UnitOfWork:    postgres.NewUnitOfWork(pool),
		Clock:         clock.System{},
		IDs:           idgen.UUIDv7{},
	})
	if err != nil {
		return err
	}

	var kafkaBroker *outbox.KafkaBroker
	var relay *outbox.Relay
	var kafkaRunners []*inbox.KafkaRunner
	if len(cfg.KafkaBrokers) > 0 {
		kafkaBroker = outbox.NewKafkaBroker(cfg.KafkaBrokers)
		relay, err = outbox.NewRelay(pool, kafkaBroker,
			outbox.WithBatchSize(cfg.OutboxRelayBatchSize),
			outbox.WithPollInterval(cfg.OutboxRelayInterval),
			outbox.WithBackoff(cfg.OutboxRelayBaseBackoff, cfg.OutboxRelayMaxBackoff),
		)
		if err != nil {
			return err
		}
		operator, operatorErr := inbox.NewOperator(pool, inbox.NewIdentityAuditRecorder(identitypostgres.NewAuditRecorder(pool)), 3, 100*time.Millisecond)
		if operatorErr != nil {
			return operatorErr
		}
		topics := []string{
			outbox.TopicFor("payment.authorized.v1"),
			outbox.TopicFor("payment.captured.v1"),
			outbox.TopicFor("payment.failed.v1"),
			outbox.TopicFor("payment.canceled.v1"),
			outbox.TopicFor("payment.refunded.v1"),
			outbox.TopicFor("payment.partially_refunded.v1"),
		}
		for _, name := range cfg.EventConsumers {
			var handler inbox.Handler
			switch name {
			case "payment-projection":
				handler = inbox.NewPaymentProjectionHandler(pool)
			case "webhook-dispatcher":
				handler = inbox.NewWebhookDispatcherHandler(pool)
			default:
				return fmt.Errorf("unknown event consumer %q", name)
			}
			if err := operator.RegisterConsumer(name, handler); err != nil {
				return err
			}
			consumer, _ := operator.Consumer(name)
			runner, runnerErr := inbox.NewKafkaRunner(cfg.KafkaBrokers, "nexo-"+name, topics, consumer, handler)
			if runnerErr != nil {
				return runnerErr
			}
			kafkaRunners = append(kafkaRunners, runner)
		}
	}

	webhookCipher, err := webhookcrypto.NewAESGCM(cfg.WebhookKey())
	if err != nil {
		return err
	}
	webhookService, err := webhookapplication.NewWebhookService(webhookapplication.Dependencies{
		Endpoints:    webhookpostgres.NewRepository(pool),
		Deliveries:   webhookpostgres.NewRepository(pool),
		Cipher:       webhookCipher,
		Resolver:     webhookclient.NetResolver{},
		Dispatcher:   webhookclient.New(),
		Audit:        webhookidentity.NewAuditRecorder(identitypostgres.NewAuditRecorder(pool)),
		UnitOfWork:   postgres.NewUnitOfWork(pool),
		Clock:        clock.System{},
		IDs:          idgen.UUIDv7{},
		AllowPrivate: cfg.WebhookAllowPrivate,
		MaxAttempts:  cfg.WebhookMaxAttempts,
		BaseBackoff:  cfg.WebhookBaseBackoff,
		MaxBackoff:   cfg.WebhookMaxBackoff,
	})
	if err != nil {
		return err
	}

	logger.Info("worker_started",
		"recovery_interval_ms", cfg.RecoveryInterval.Milliseconds(),
		"recovery_batch_size", cfg.RecoveryBatchSize,
		"reconciliation_interval_ms", cfg.ReconciliationInterval.Milliseconds(),
		"reconciliation_batch_size", cfg.ReconciliationBatchSize,
		"outbox_relay_interval_ms", cfg.OutboxRelayInterval.Milliseconds(),
		"outbox_relay_batch_size", cfg.OutboxRelayBatchSize,
		"workers_max_goroutines", cfg.WorkersMaxGoroutines,
		"kafka_brokers", len(cfg.KafkaBrokers),
	)

	if cfg.WorkerMetricsAddr != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
		mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
			text, metricsErr := observability.MetricsText()
			if metricsErr != nil {
				http.Error(w, "metrics unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/plain; version=0.0.4")
			_, _ = w.Write([]byte(text))
		})
		metricsServer := &httpserver.Server{
			HTTP: &http.Server{
				Addr:              cfg.WorkerMetricsAddr,
				Handler:           mux,
				ReadHeaderTimeout: 5 * time.Second,
			},
			ShutdownTimeout: cfg.ShutdownTimeout,
			Logger:          logger,
		}
		go func() {
			if err := metricsServer.Run(ctx); err != nil {
				logger.Error("worker_metrics_server_failed", "error", err)
			}
		}()
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(cfg.RecoveryInterval)
		defer ticker.Stop()
		reconciliationTicker := time.NewTicker(cfg.ReconciliationInterval)
		defer reconciliationTicker.Stop()
		// Reconciliation runs before ResolveUnknown so a discrepancy resolved
		// from statements is not raced by the provider-status resolver;
		// ResolveUnknown then reconciles any stale 202 response left by that
		// path. The reconciliation ticker lets pending runs advance without
		// running provider-status recovery on every tick.
		runReconciliation(runCtx, reconciliationService, logger, cfg.ReconciliationBatchSize, cfg.WorkersMaxGoroutines)
		runRecovery(runCtx, recovery, metrics, logger, cfg.RecoveryBatchSize, cfg.WorkersMaxGoroutines)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runReconciliation(runCtx, reconciliationService, logger, cfg.ReconciliationBatchSize, cfg.WorkersMaxGoroutines)
				runRecovery(runCtx, recovery, metrics, logger, cfg.RecoveryBatchSize, cfg.WorkersMaxGoroutines)
			case <-reconciliationTicker.C:
				runReconciliation(runCtx, reconciliationService, logger, cfg.ReconciliationBatchSize, cfg.WorkersMaxGoroutines)
			}
		}
	}()
	relayDone := make(chan struct{})
	if relay != nil {
		go func() {
			defer close(relayDone)
			if err := relay.Run(runCtx); err != nil {
				logger.Error("outbox_relay_failed", "error", err)
			}
		}()
	} else {
		close(relayDone)
	}
	webhookDone := make(chan struct{})
	go func() {
		defer close(webhookDone)
		ticker := time.NewTicker(cfg.WebhookDispatchInterval)
		defer ticker.Stop()
		for {
			report, dispatchErr := webhookService.DispatchPending(runCtx, cfg.WebhookDispatchBatch)
			if dispatchErr != nil && runCtx.Err() == nil {
				logger.Error("webhook_dispatch_failed", "error", dispatchErr)
			} else if report.Scanned > 0 {
				logger.Info("webhook_dispatch_run", "scanned", report.Scanned, "delivered", report.Delivered, "retried", report.Retried, "dead", report.Dead)
			}
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	consumersDone := make(chan struct{})
	if len(kafkaRunners) > 0 {
		go func() {
			defer close(consumersDone)
			var wg sync.WaitGroup
			for _, runner := range kafkaRunners {
				wg.Add(1)
				go func(runner *inbox.KafkaRunner) {
					defer wg.Done()
					if err := runner.Run(runCtx); err != nil {
						logger.Error("event_consumer_failed", "error", err)
					}
				}(runner)
			}
			wg.Wait()
		}()
	} else {
		close(consumersDone)
	}

	<-ctx.Done()
	cancelRun()
	logger.Info("worker_stopping", "timeout_ms", cfg.ShutdownTimeout.Milliseconds())
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelShutdown()
	waitForShutdown := func(name string, finished <-chan struct{}) {
		select {
		case <-finished:
		case <-shutdownCtx.Done():
			logger.Error("worker_shutdown_timeout", "task", name)
		}
	}
	waitForShutdown("recovery", done)
	waitForShutdown("outbox_relay", relayDone)
	waitForShutdown("event_consumers", consumersDone)
	waitForShutdown("webhook_dispatcher", webhookDone)
	if kafkaBroker != nil {
		_ = kafkaBroker.Close()
	}
	logger.Info("worker_stopped")
	return nil
}

func runReconciliation(
	ctx context.Context,
	reconciliation *reconciliationapplication.ReconciliationService,
	logger interface {
		Info(msg string, args ...any)
		Error(msg string, args ...any)
	},
	reconciliationBatchSize int,
	maxGoroutines int,
) {
	if maxGoroutines <= 0 {
		maxGoroutines = 4
	}
	sem := make(chan struct{}, maxGoroutines)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-sem }()
	report, err := reconciliation.ExecutePending(ctx, reconciliationBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			logger.Error("reconciliation_failed", "error", err)
		}
		return
	}
	if report.Scanned > 0 {
		logger.Info("reconciliation_run",
			"scanned", report.Scanned,
			"completed", report.Completed,
			"failed", report.Failed,
		)
	}
}

func runRecovery(
	ctx context.Context,
	recovery *application.RecoveryService,
	metrics *application.IdempotencyMetrics,
	logger interface {
		Info(msg string, args ...any)
		Error(msg string, args ...any)
	},
	batchSize int,
	maxGoroutines int,
) {
	if maxGoroutines <= 0 {
		maxGoroutines = 4
	}
	sem := make(chan struct{}, maxGoroutines)
	runBounded := func(task func()) {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-sem }()
		task()
	}
	recoverPending := func() {
		report, err := recovery.RecoverPending(ctx, batchSize)
		if err != nil {
			if ctx.Err() == nil {
				logger.Error("recovery_failed", "error", err)
			}
			return
		}
		if report.Scanned > 0 {
			snapshot := metrics.Snapshot()
			logger.Info("recovery_run",
				"scanned", report.Scanned,
				"completed", report.Completed,
				"retried", report.Retried,
				"still_unknown", report.StillUnknown,
				"keys_in_progress", snapshot.KeysInProgress,
				"keys_recovered", snapshot.KeysRecovered,
				"keys_retried", snapshot.KeysRetried,
				"keys_still_unknown", snapshot.KeysStillUnknown,
			)
		}
	}
	resolveRefunds := func() {
		report, err := recovery.ResolveOpenRefunds(ctx, batchSize)
		if err != nil {
			if ctx.Err() == nil {
				logger.Error("refund_recovery_failed", "error", err)
			}
			return
		}
		if report.Scanned > 0 {
			logger.Info("refund_recovery_run",
				"scanned", report.Scanned,
				"completed", report.Completed,
				"still_unknown", report.StillUnknown,
			)
		}
	}
	// Pending idempotency keys and refunds are independent and run bounded by
	// maxGoroutines. Reconciliation runs on its own ticker; ResolveUnknown
	// reconciles any stale 202 response left by provider-status resolution.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		runBounded(recoverPending)
	}()
	go func() {
		defer wg.Done()
		runBounded(resolveRefunds)
	}()
	wg.Wait()

	runBounded(func() {
		report, err := recovery.ResolveUnknown(ctx, batchSize)
		if err != nil {
			if ctx.Err() == nil {
				logger.Error("unknown_recovery_failed", "error", err)
			}
			return
		}
		if report.Scanned > 0 {
			logger.Info("unknown_recovery_run",
				"scanned", report.Scanned,
				"resolved", report.Resolved,
				"still_unknown", report.StillUnknown,
			)
		}
	})
}

func buildGateway(cfg config.Config) (providers.Gateway, error) {
	if strings.TrimSpace(cfg.ProvidersJSON) != "" {
		configs, err := providers.ParseProviderConfigs(cfg.ProvidersJSON)
		if err != nil {
			return nil, err
		}
		registry, err := providers.NewRegistry(configs)
		if err != nil {
			return nil, err
		}
		providerID := cfg.DefaultProviderID
		if providerID == "" {
			providerID = configs[0].ID
		}
		guard := resilience.NewGuard(resilience.Config{
			Breaker: resilience.BreakerConfig{
				FailureThreshold: cfg.RoutingBreakerFailures,
				OpenFor:          cfg.RoutingBreakerOpen,
				HalfOpenMaxCalls: cfg.ProviderBreakerHalfOpenCalls,
			},
			Bulkhead: resilience.BulkheadConfig{
				MaxConcurrent: cfg.ProviderBulkheadMaxConcurrent,
				MaxWait:       cfg.ProviderBulkheadMaxWait,
			},
			Retry: resilience.RetryConfig{
				MaxAttempts: cfg.ProviderRetryMaxAttempts,
				BaseDelay:   cfg.ProviderRetryBaseDelay,
				MaxDelay:    cfg.ProviderRetryMaxDelay,
			},
			ObservationWindow: cfg.RoutingHealthWindow,
		})
		for _, providerCfg := range configs {
			guard.Register(providerCfg.ID)
		}
		return resilience.NewGateway(providers.NewMultiGateway(registry, providerID), guard), nil
	}
	stubGateway, err := buildStubGateway(cfg)
	if err != nil {
		return nil, err
	}
	providerID := cfg.DefaultProviderID
	if providerID == "" {
		providerID = "stub"
	}
	guard := resilience.NewGuard(resilience.Config{
		Breaker: resilience.BreakerConfig{
			FailureThreshold: cfg.RoutingBreakerFailures,
			OpenFor:          cfg.RoutingBreakerOpen,
			HalfOpenMaxCalls: cfg.ProviderBreakerHalfOpenCalls,
		},
		Bulkhead: resilience.BulkheadConfig{
			MaxConcurrent: cfg.ProviderBulkheadMaxConcurrent,
			MaxWait:       cfg.ProviderBulkheadMaxWait,
		},
		Retry: resilience.RetryConfig{
			MaxAttempts: cfg.ProviderRetryMaxAttempts,
			BaseDelay:   cfg.ProviderRetryBaseDelay,
			MaxDelay:    cfg.ProviderRetryMaxDelay,
		},
		ObservationWindow: cfg.RoutingHealthWindow,
	})
	guard.Register(providerID)
	return resilience.NewGateway(stubGateway, guard), nil
}

func buildFeeSchedule(cfg config.Config) (ledgerapplication.FeeSchedule, error) {
	overrides := make([]ledgerapplication.FeeRule, 0, len(cfg.CaptureFeeOverrides))
	for _, override := range cfg.CaptureFeeOverrides {
		rule := ledgerapplication.FeeRule{
			TenantID:   override.TenantID,
			ProviderID: override.ProviderID,
			FixedMinor: override.FixedMinor,
		}
		if override.BPS != nil {
			rule.BPS = *override.BPS
		}
		overrides = append(overrides, rule)
	}
	return ledgerapplication.NewFeeSchedule(cfg.CaptureFeeBPS, cfg.CaptureFeeFixedMinor, overrides)
}

func buildStubGateway(cfg config.Config) (*stub.Gateway, error) {
	gateway, err := stub.NewConfigured(
		cfg.StubAuthorizeOutcome,
		cfg.StubCaptureOutcome,
		cfg.StubCancelOutcome,
		cfg.StubFailureClass,
	)
	if err != nil {
		return nil, err
	}
	if cfg.StubStateFile != "" {
		if err := gateway.EnableStateFile(cfg.StubStateFile); err != nil {
			return nil, err
		}
	}
	return gateway, nil
}
