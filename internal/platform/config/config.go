// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config holds the runtime configuration shared by cmd/api and cmd/worker.
type Config struct {
	DatabaseURL            string
	HTTPAddr               string
	DevAuthToken           string
	DevTenantID            string
	DefaultProviderID      string
	StubAuthorizeOutcome   string
	StubCaptureOutcome     string
	StubCancelOutcome      string
	StubFailureClass       string
	StubAuthorizeDelay     time.Duration
	IdempotencyWaitTimeout time.Duration
	AutoMigrate            bool
	LogLevel               string
	ShutdownTimeout        time.Duration
}

// FromEnv reads configuration from NEXO_* environment variables.
func FromEnv() (Config, error) {
	cfg := Config{
		DatabaseURL:            getenv("NEXO_DATABASE_URL", "postgres://nexo:nexo@localhost:5432/nexo?sslmode=disable"),
		HTTPAddr:               getenv("NEXO_HTTP_ADDR", ":8080"),
		DevAuthToken:           getenv("NEXO_DEV_AUTH_TOKEN", "nexo_dev_token"),
		DevTenantID:            getenv("NEXO_DEV_TENANT_ID", "ten_dev"),
		DefaultProviderID:      getenv("NEXO_DEFAULT_PROVIDER_ID", "stub"),
		StubAuthorizeOutcome:   getenv("NEXO_STUB_AUTHORIZE_OUTCOME", "SUCCEEDED"),
		StubCaptureOutcome:     getenv("NEXO_STUB_CAPTURE_OUTCOME", "SUCCEEDED"),
		StubCancelOutcome:      getenv("NEXO_STUB_CANCEL_OUTCOME", "SUCCEEDED"),
		StubFailureClass:       getenv("NEXO_STUB_FAILURE_CLASS", "DECLINED"),
		LogLevel:               getenv("NEXO_LOG_LEVEL", "info"),
		ShutdownTimeout:        10 * time.Second,
		IdempotencyWaitTimeout: 5 * time.Second,
	}

	auto, err := strconv.ParseBool(getenv("NEXO_AUTO_MIGRATE", "true"))
	if err != nil {
		return Config{}, fmt.Errorf("NEXO_AUTO_MIGRATE: %w", err)
	}
	cfg.AutoMigrate = auto

	if cfg.ShutdownTimeout, err = durationMillisEnv("NEXO_SHUTDOWN_TIMEOUT_MS", cfg.ShutdownTimeout, false); err != nil {
		return Config{}, err
	}
	if cfg.IdempotencyWaitTimeout, err = durationMillisEnv("NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS", cfg.IdempotencyWaitTimeout, false); err != nil {
		return Config{}, err
	}
	if cfg.StubAuthorizeDelay, err = durationMillisEnv("NEXO_STUB_AUTHORIZE_DELAY_MS", 0, true); err != nil {
		return Config{}, err
	}

	if cfg.DevAuthToken == "" || cfg.DevTenantID == "" {
		return Config{}, fmt.Errorf("NEXO_DEV_AUTH_TOKEN and NEXO_DEV_TENANT_ID must not be empty")
	}
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("NEXO_DATABASE_URL must not be empty")
	}
	return cfg, nil
}

func durationMillisEnv(key string, fallback time.Duration, allowZero bool) (time.Duration, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 0 || (!allowZero && ms == 0) {
		return 0, fmt.Errorf("%s: invalid value %q", key, raw)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}
