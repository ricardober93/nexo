// Command api is the HTTP composition root of Nexo.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	identityhttp "github.com/ricardober93/nexo/internal/identity/adapters/http"
	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	paymenthttp "github.com/ricardober93/nexo/internal/payments/adapters/http"
	paymentpostgres "github.com/ricardober93/nexo/internal/payments/adapters/postgres"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/platform/clock"
	"github.com/ricardober93/nexo/internal/platform/config"
	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/platform/problem"
	"github.com/ricardober93/nexo/internal/providers"
	"github.com/ricardober93/nexo/internal/providers/adapters/stub"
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

	pool, err := postgres.WaitForPool(ctx, cfg.DatabaseURL, 30*time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()

	if cfg.AutoMigrate {
		if err := migrations.Up(ctx, cfg.DatabaseURL); err != nil {
			return err
		}
	}

	gateway, err := buildStubGateway(cfg)
	if err != nil {
		return err
	}
	if cfg.StubAuthorizeDelay > 0 {
		gateway.SetDelay(stub.OperationAuthorize, cfg.StubAuthorizeDelay)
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
		DefaultProviderID:      cfg.DefaultProviderID,
		Idempotency:            paymentpostgres.NewIdempotencyStore(pool),
		Presenter:              paymenthttp.Presenter{},
		IdempotencyWaitTimeout: cfg.IdempotencyWaitTimeout,
	})
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           buildRouter(cfg, logger, pool, service),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http_server_started", "addr", cfg.HTTPAddr)
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	logger.Info("http_server_stopping", "timeout_ms", cfg.ShutdownTimeout.Milliseconds())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	logger.Info("http_server_stopped")
	return nil
}

func buildRouter(cfg config.Config, logger *slog.Logger, pool *pgxpool.Pool, service *application.PaymentService) http.Handler {
	r := chi.NewRouter()
	r.Use(httpserver.RequestID)
	r.Use(httpserver.Logging(logger))
	r.Use(httpserver.Recover(logger))

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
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

	r.Route("/v1", func(r chi.Router) {
		r.Use(identityhttp.DevAuth(cfg.DevAuthToken, cfg.DevTenantID))
		paymenthttp.NewHandler(service, logger).Register(r)
	})
	return r
}

func buildStubGateway(cfg config.Config) (*stub.Gateway, error) {
	authorize, err := parseStubOutcome("NEXO_STUB_AUTHORIZE_OUTCOME", cfg.StubAuthorizeOutcome, cfg.StubFailureClass)
	if err != nil {
		return nil, err
	}
	capture, err := parseStubOutcome("NEXO_STUB_CAPTURE_OUTCOME", cfg.StubCaptureOutcome, cfg.StubFailureClass)
	if err != nil {
		return nil, err
	}
	cancel, err := parseStubOutcome("NEXO_STUB_CANCEL_OUTCOME", cfg.StubCancelOutcome, cfg.StubFailureClass)
	if err != nil {
		return nil, err
	}
	return stub.NewWithOutcomes(stub.Outcomes{Authorize: authorize, Capture: capture, Cancel: cancel}), nil
}

func parseStubOutcome(envName, rawOutcome, rawFailureClass string) (stub.Outcome, error) {
	switch strings.ToUpper(rawOutcome) {
	case providers.StatusSucceeded:
		return stub.Success(), nil
	case providers.StatusFailed:
		failureClass := strings.ToUpper(rawFailureClass)
		switch failureClass {
		case providers.FailureDeclined, providers.FailureRejected, providers.FailureUnavailable:
		default:
			return stub.Outcome{}, fmt.Errorf("NEXO_STUB_FAILURE_CLASS: unsupported value %q", rawFailureClass)
		}
		return stub.Outcome{Result: providers.OperationResult{Status: providers.StatusFailed, FailureClass: failureClass}}, nil
	case providers.StatusUnknown:
		return stub.UnknownOutcome(), nil
	default:
		return stub.Outcome{}, fmt.Errorf("%s: unsupported value %q", envName, rawOutcome)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
