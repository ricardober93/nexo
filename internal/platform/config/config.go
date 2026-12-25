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
	DatabaseURL          string
	HTTPAddr             string
	DevAuthToken         string
	DevTenantID          string
	DefaultProviderID    string
	StubAuthorizeOutcome string
	StubCaptureOutcome   string
	StubCancelOutcome    string
	StubFailureClass     string
	AutoMigrate          bool
	LogLevel             string
	ShutdownTimeout      time.Duration
}

// FromEnv reads configuration from NEXO_* environment variables.
func FromEnv() (Config, error) {
	cfg := Config{
		DatabaseURL:          getenv("NEXO_DATABASE_URL", "postgres://nexo:nexo@localhost:5432/nexo?sslmode=disable"),
		HTTPAddr:             getenv("NEXO_HTTP_ADDR", ":8080"),
		DevAuthToken:         getenv("NEXO_DEV_AUTH_TOKEN", "nexo_dev_token"),
		DevTenantID:          getenv("NEXO_DEV_TENANT_ID", "ten_dev"),
		DefaultProviderID:    getenv("NEXO_DEFAULT_PROVIDER_ID", "stub"),
		StubAuthorizeOutcome: getenv("NEXO_STUB_AUTHORIZE_OUTCOME", "SUCCEEDED"),
		StubCaptureOutcome:   getenv("NEXO_STUB_CAPTURE_OUTCOME", "SUCCEEDED"),
		StubCancelOutcome:    getenv("NEXO_STUB_CANCEL_OUTCOME", "SUCCEEDED"),
		StubFailureClass:     getenv("NEXO_STUB_FAILURE_CLASS", "DECLINED"),
		LogLevel:             getenv("NEXO_LOG_LEVEL", "info"),
		ShutdownTimeout:      10 * time.Second,
	}

	auto, err := strconv.ParseBool(getenv("NEXO_AUTO_MIGRATE", "true"))
	if err != nil {
		return Config{}, fmt.Errorf("NEXO_AUTO_MIGRATE: %w", err)
	}
	cfg.AutoMigrate = auto

	if raw := os.Getenv("NEXO_SHUTDOWN_TIMEOUT_MS"); raw != "" {
		ms, err := strconv.Atoi(raw)
		if err != nil || ms <= 0 {
			return Config{}, fmt.Errorf("NEXO_SHUTDOWN_TIMEOUT_MS: invalid value %q", raw)
		}
		cfg.ShutdownTimeout = time.Duration(ms) * time.Millisecond
	}

	if cfg.DevAuthToken == "" || cfg.DevTenantID == "" {
		return Config{}, fmt.Errorf("NEXO_DEV_AUTH_TOKEN and NEXO_DEV_TENANT_ID must not be empty")
	}
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("NEXO_DATABASE_URL must not be empty")
	}
	return cfg, nil
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}
