// Command api is the HTTP composition root of Nexo.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	identityhttp "github.com/ricardober93/nexo/internal/identity/adapters/http"
	identityjwt "github.com/ricardober93/nexo/internal/identity/adapters/jwt"
	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	ledgerhttp "github.com/ricardober93/nexo/internal/ledger/adapters/http"
	ledgerpostgres "github.com/ricardober93/nexo/internal/ledger/adapters/postgres"
	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	paymenthttp "github.com/ricardober93/nexo/internal/payments/adapters/http"
	paymentpostgres "github.com/ricardober93/nexo/internal/payments/adapters/postgres"
	paymenttimeline "github.com/ricardober93/nexo/internal/payments/adapters/timeline"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/platform/clock"
	"github.com/ricardober93/nexo/internal/platform/config"
	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/observability"
	"github.com/ricardober93/nexo/internal/platform/outbox"
	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/platform/problem"
	"github.com/ricardober93/nexo/internal/platform/ratelimit"
	"github.com/ricardober93/nexo/internal/platform/resilience"
	"github.com/ricardober93/nexo/internal/providers"
	"github.com/ricardober93/nexo/internal/providers/adapters/stub"
	reconciliationhttp "github.com/ricardober93/nexo/internal/reconciliation/adapters/http"
	reconciliationidentity "github.com/ricardober93/nexo/internal/reconciliation/adapters/identity"
	reconciliationpayments "github.com/ricardober93/nexo/internal/reconciliation/adapters/payments"
	reconciliationpostgres "github.com/ricardober93/nexo/internal/reconciliation/adapters/postgres"
	reconciliationstatement "github.com/ricardober93/nexo/internal/reconciliation/adapters/statement"
	reconciliationapplication "github.com/ricardober93/nexo/internal/reconciliation/application"
	riskhttp "github.com/ricardober93/nexo/internal/risk/adapters/http"
	riskidentity "github.com/ricardober93/nexo/internal/risk/adapters/identity"
	riskpayments "github.com/ricardober93/nexo/internal/risk/adapters/payments"
	riskpostgres "github.com/ricardober93/nexo/internal/risk/adapters/postgres"
	riskapplication "github.com/ricardober93/nexo/internal/risk/application"
	routinghttp "github.com/ricardober93/nexo/internal/routing/adapters/http"
	routingpayments "github.com/ricardober93/nexo/internal/routing/adapters/payments"
	routingpostgres "github.com/ricardober93/nexo/internal/routing/adapters/postgres"
	routingproviders "github.com/ricardober93/nexo/internal/routing/adapters/providers"
	routingapplication "github.com/ricardober93/nexo/internal/routing/application"
	webhookcrypto "github.com/ricardober93/nexo/internal/webhooks/adapters/crypto"
	webhookhttp "github.com/ricardober93/nexo/internal/webhooks/adapters/http"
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
	logger := httpserver.NewLogger(cfg.LogLevel, "nexo-api")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownObservability, err := observability.Setup(ctx, observability.Config{
		ServiceName:  "nexo-api",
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

	verifier, devIssuer, err := buildTokenVerifier(cfg)
	if err != nil {
		return err
	}
	authorizer := identityapplication.NewAuthorizer()
	apiKeyService, err := identityapplication.NewAPIKeyService(identityapplication.APIKeyServiceDependencies{
		Store:      identitypostgres.NewAPIKeyStore(pool),
		Merchants:  identitypostgres.NewMerchantDirectory(pool),
		Audit:      identitypostgres.NewAuditRecorder(pool),
		UnitOfWork: postgres.NewUnitOfWork(pool),
		Clock:      clock.System{},
		IDs:        idgen.UUIDv7{},
	})
	if err != nil {
		return err
	}
	authenticator := identityhttp.NewAuthenticator(verifier, apiKeyService, logger)
	limiter := ratelimit.NewTokenBucketLimiter(ratelimit.Config{
		TenantLimit: cfg.RateLimitTenantRequests,
		APIKeyLimit: cfg.RateLimitAPIKeyRequests,
		Window:      cfg.RateLimitWindow,
	})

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
	gateway, defaultProviderID, providerRegistry, err := buildGateway(cfg, guard)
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
	ledgerHandler := ledgerhttp.NewHandler(ledgerService, logger, authorizer)
	routingRepo := routingpostgres.NewRepository(pool)
	var routingHealth routingapplication.HealthSource = routingproviders.StaticSource{ProviderID: defaultProviderID}
	if providerRegistry != nil {
		routingHealth = routingproviders.NewSource(providerRegistry, routingproviders.GuardMetrics{Guard: guard}, routingproviders.Defaults{
			SuccessRate:  cfg.RoutingDefaultSuccess,
			LatencyP95Ms: cfg.RoutingDefaultLatencyMS,
		})
	}
	routingService, err := routingapplication.NewRoutingService(routingapplication.Dependencies{
		Policies: routingRepo, Decisions: routingRepo, Health: routingHealth,
		UnitOfWork: postgres.NewUnitOfWork(pool), Clock: clock.System{}, IDs: idgen.UUIDv7{},
	})
	if err != nil {
		return err
	}
	routingRouter := routingpayments.NewRouter(routingService)

	riskStore := riskpostgres.NewStore(pool)
	var paymentService *application.PaymentService
	riskHistory := riskpayments.NewHistorySource(riskpayments.ConfirmedStatsFunc(
		func(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (int64, int64, error) {
			return paymentService.ConfirmedStats(ctx, tenantID, merchantID, currency, from, to)
		},
	))
	riskService, err := riskapplication.NewRiskService(riskapplication.Dependencies{
		Policies: riskStore, Decisions: riskStore, Reviews: riskStore,
		History:    riskHistory,
		Audit:      riskidentity.NewAuditRecorder(identitypostgres.NewAuditRecorder(pool)),
		UnitOfWork: postgres.NewUnitOfWork(pool),
		Clock:      clock.System{},
		IDs:        idgen.UUIDv7{},
	})
	if err != nil {
		return err
	}
	riskAdapter := riskpayments.NewAdapter(riskService)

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

	service, err := application.NewPaymentService(application.Dependencies{
		Payments:               paymentpostgres.NewPaymentRepository(pool),
		Attempts:               paymentpostgres.NewAttemptRepository(pool),
		History:                paymentpostgres.NewHistoryRepository(pool),
		Merchants:              identitypostgres.NewMerchantDirectory(pool),
		UnitOfWork:             postgres.NewUnitOfWork(pool),
		Clock:                  clock.System{},
		IDs:                    idgen.UUIDv7{},
		Gateway:                gateway,
		DefaultProviderID:      defaultProviderID,
		Idempotency:            paymentpostgres.NewIdempotencyStore(pool),
		ProviderOperations:     paymentpostgres.NewProviderOperationRepository(pool),
		Refunds:                paymentpostgres.NewRefundRepository(pool),
		Events:                 outbox.NewPublisher(pool),
		Presenter:              paymenthttp.Presenter{},
		Ledger:                 observability.NewLedgerPoster(ledgerService),
		Fees:                   feeSchedule,
		Reconciliation:         paymentpostgres.NewReconciliationRepository(pool),
		Router:                 routingRouter,
		Risk:                   riskAdapter,
		Timeline:               paymenttimeline.NewReader(ledgerService, webhookService, routingService),
		IdempotencyWaitTimeout: cfg.IdempotencyWaitTimeout,
		IdempotencyLease:       cfg.IdempotencyLease,
		OwnerID:                fmt.Sprintf("%s-api-%d", cfg.InstanceID, os.Getpid()),
	})
	if err != nil {
		return err
	}
	paymentService = service

	statementClient, ok := gateway.(providers.StatementClient)
	if !ok {
		return errors.New("reconciliation: gateway does not implement StatementClient")
	}
	reconciliationService, err := reconciliationapplication.NewReconciliationService(reconciliationapplication.Dependencies{
		Runs:          reconciliationpostgres.NewRepository(pool),
		Discrepancies: reconciliationpostgres.NewRepository(pool),
		ExternalOps:   reconciliationpostgres.NewRepository(pool),
		InternalOps:   reconciliationpayments.NewSource(service),
		Statements:    reconciliationstatement.NewSource(statementClient),
		Resolver:      reconciliationpayments.NewResolver(service),
		Audit:         reconciliationidentity.NewAuditRecorder(identitypostgres.NewAuditRecorder(pool)),
		UnitOfWork:    postgres.NewUnitOfWork(pool),
		Clock:         clock.System{},
		IDs:           idgen.UUIDv7{},
	})
	if err != nil {
		return err
	}
	reconciliationHandler := reconciliationhttp.NewHandler(reconciliationService, logger, authorizer)
	webhookHandler := webhookhttp.NewHandler(webhookService, logger, authorizer)
	routingHandler := routinghttp.NewHandler(routingService, logger, authorizer)
	rHandler := riskhttp.NewHandler(riskService, logger, authorizer)

	if cfg.ProfileAddr != "" {
		profileServer := &http.Server{
			Addr:              cfg.ProfileAddr,
			Handler:           http.DefaultServeMux,
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			if err := profileServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("profile_server_failed", "error", err)
			}
		}()
		logger.Info("profile_server_started", "addr", cfg.ProfileAddr)
	}

	server := &httpserver.Server{
		HTTP: &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           buildRouter(cfg, logger, pool, service, riskAdapter, ledgerHandler, reconciliationHandler, webhookHandler, routingHandler, rHandler, guard, authenticator, apiKeyService, authorizer, devIssuer, limiter),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
		},
		ShutdownTimeout: cfg.ShutdownTimeout,
		Logger:          logger,
	}
	return server.Run(ctx)
}

func buildRouter(
	cfg config.Config,
	logger *slog.Logger,
	pool *pgxpool.Pool,
	service *application.PaymentService,
	riskAdapter *riskpayments.Adapter,
	ledgerHandler *ledgerhttp.Handler,
	reconciliationHandler *reconciliationhttp.Handler,
	webhookHandler *webhookhttp.Handler,
	routingHandler *routinghttp.Handler,
	riskHandler *riskhttp.Handler,
	guard *resilience.Guard,
	authenticator *identityhttp.Authenticator,
	apiKeyService *identityapplication.APIKeyService,
	authorizer identityapplication.Authorizer,
	devIssuer *identityjwt.DevIssuer,
	limiter ratelimit.RateLimiter,
) http.Handler {
	r := chi.NewRouter()
	r.Use(observability.HTTPMiddleware)
	r.Use(httpserver.RequestID)
	r.Use(httpserver.Logging(logger))
	r.Use(httpserver.Recover(logger))

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.Get("/metrics", func(w http.ResponseWriter, r *http.Request) {
		text, err := webhookHandler.MetricsText(r.Context())
		if err != nil {
			problem.Write(w, r, problem.Problem{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Title: "Internal error", Detail: "metrics unavailable"})
			return
		}
		if guard != nil {
			text += guard.MetricsText()
		}
		otelText, err := observability.MetricsText()
		if err != nil {
			problem.Write(w, r, problem.Problem{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Title: "Internal error", Detail: "metrics unavailable"})
			return
		}
		text += otelText
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(text))
	})
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			problem.Write(w, r, problem.Problem{
				Status: http.StatusServiceUnavailable,
				Code:   "NOT_READY",
				Title:  "Service unavailable",
				Detail: "database is not reachable",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

	if devIssuer != nil {
		identityhttp.NewDevTokenHandler(devIssuer).Register(r)
	}

	r.Route("/v1", func(r chi.Router) {
		r.Use(authenticator.Middleware)
		r.Use(ratelimit.Middleware(limiter))
		paymenthttp.NewHandler(service, riskAdapter, riskAdapter, logger, authorizer).Register(r)
		ledgerHandler.Register(r)
		reconciliationHandler.Register(r)
		webhookHandler.Register(r)
		routingHandler.Register(r)
		riskHandler.Register(r)
		identityhttp.NewAPIKeyHandler(apiKeyService, authorizer, logger).Register(r)
	})
	return r
}

func buildTokenVerifier(cfg config.Config) (identityapplication.TokenVerifier, *identityjwt.DevIssuer, error) {
	if cfg.AuthJWKSURL != "" {
		verifier, err := identityjwt.NewVerifier(identityjwt.Config{
			Issuer:   cfg.AuthIssuer,
			Audience: cfg.AuthAudience,
			JWKSURL:  cfg.AuthJWKSURL,
		})
		if err != nil {
			return nil, nil, err
		}
		return verifier, nil, nil
	}
	if !cfg.AuthDevMode {
		return nil, nil, errors.New("auth: NEXO_AUTH_JWKS_URL is required when NEXO_AUTH_DEV_MODE is false")
	}
	issuer, err := identityjwt.NewDevIssuer(cfg.AuthIssuer, cfg.AuthAudience)
	if err != nil {
		return nil, nil, err
	}
	return issuer, issuer, nil
}

func buildGateway(cfg config.Config, guard *resilience.Guard) (providers.Gateway, string, *providers.Registry, error) {
	if strings.TrimSpace(cfg.ProvidersJSON) != "" {
		configs, err := providers.ParseProviderConfigs(cfg.ProvidersJSON)
		if err != nil {
			return nil, "", nil, err
		}
		registry, err := providers.NewRegistry(configs)
		if err != nil {
			return nil, "", nil, err
		}
		providerID := cfg.DefaultProviderID
		if providerID == "" {
			providerID = configs[0].ID
		}
		for _, providerCfg := range configs {
			guard.Register(providerCfg.ID)
		}
		gateway := resilience.NewGateway(providers.NewMultiGateway(registry, providerID), guard)
		return gateway, providerID, registry, nil
	}
	gateway, err := buildStubGateway(cfg)
	if err != nil {
		return nil, "", nil, err
	}
	if cfg.StubAuthorizeDelay > 0 {
		gateway.SetDelay(stub.OperationAuthorize, cfg.StubAuthorizeDelay)
	}
	providerID := cfg.DefaultProviderID
	if providerID == "" {
		providerID = "stub"
	}
	guard.Register(providerID)
	return resilience.NewGateway(gateway, guard), providerID, nil, nil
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
	if cfg.StubCrashAfterAuthorize {
		gateway.SetPostProcessHook(stub.OperationAuthorize, func() {
			// Simulates a crash after the provider processed the operation and
			// before the API could persist the outcome.
			os.Exit(3)
		})
	}
	return gateway, nil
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

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
