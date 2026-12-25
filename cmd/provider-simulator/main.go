// Command provider-simulator serves the three simulated payment providers
// used by Nexo's contract suite and local development.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/providers/adapters/simulator"
	"github.com/ricardober93/nexo/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", getenv("NEXO_SIMULATOR_ADDR", ":8081"), "HTTP listen address")
	databaseURL := flag.String("database-url", getenv("NEXO_DATABASE_URL", "postgres://nexo:nexo@localhost:5432/nexo?sslmode=disable"), "PostgreSQL connection URL")
	providersCSV := flag.String("providers", getenv("NEXO_SIMULATOR_PROVIDERS", "alpha-pay,beta-pay,gamma-pay"), "comma-separated provider ids")
	latencyMS := flag.Int("latency-ms", envInt("NEXO_SIMULATOR_LATENCY_MS", 0), "default latency in milliseconds for every operation")
	autoMigrate := flag.Bool("auto-migrate", envBool("NEXO_SIMULATOR_AUTO_MIGRATE", true), "apply migrations on startup")
	logLevel := flag.String("log-level", getenv("NEXO_LOG_LEVEL", "info"), "log level")
	flag.Parse()

	if *latencyMS < 0 {
		return fmt.Errorf("-latency-ms must be zero or positive")
	}
	providerIDs, err := parseProviders(*providersCSV)
	if err != nil {
		return err
	}
	configs := make([]simulator.ProviderConfig, 0, len(providerIDs))
	for _, id := range providerIDs {
		configs = append(configs, simulator.DefaultProviderConfig(id, time.Duration(*latencyMS)*time.Millisecond))
	}

	logger := httpserver.NewLogger(*logLevel, "nexo-provider-simulator")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := postgres.WaitForPool(ctx, *databaseURL, 30*time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()

	if *autoMigrate {
		if err := migrations.Up(ctx, *databaseURL); err != nil {
			return err
		}
	}

	service, err := simulator.NewService(simulator.NewPostgresStore(pool), configs)
	if err != nil {
		return err
	}

	shutdownTimeout := time.Duration(envInt("NEXO_SHUTDOWN_TIMEOUT_MS", 10000)) * time.Millisecond
	if shutdownTimeout <= 0 {
		shutdownTimeout = 10 * time.Second
	}

	server := &http.Server{
		Addr:              *addr,
		Handler:           simulator.NewHTTPHandler(service, logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("provider_simulator_started", "addr", *addr, "providers", strings.Join(providerIDs, ","))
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

	logger.Info("provider_simulator_stopping", "timeout_ms", shutdownTimeout.Milliseconds())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	logger.Info("provider_simulator_stopped")
	return nil
}

func parseProviders(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		if id == "" {
			continue
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate provider %q", id)
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one provider is required")
	}
	return out, nil
}

func getenv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) int {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func envBool(key string, fallback bool) bool {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return value
}
