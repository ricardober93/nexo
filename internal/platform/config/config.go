// Package config loads runtime configuration from environment variables.
package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// WebhookKey derives the 32-byte AES-GCM key for webhook secrets.
func (c Config) WebhookKey() []byte {
	if len(c.WebhookEncryptionKey) == 32 {
		return []byte(c.WebhookEncryptionKey)
	}
	if c.WebhookEncryptionKey == "" {
		sum := sha256.Sum256([]byte("nexo-dev-webhook-key"))
		return sum[:]
	}
	sum := sha256.Sum256([]byte(c.WebhookEncryptionKey))
	return sum[:]
}

// CaptureFeeOverride configures a capture fee rule for a tenant and/or
// provider. Empty values act as wildcards.
type CaptureFeeOverride struct {
	TenantID   string `json:"tenant_id"`
	ProviderID string `json:"provider_id"`
	BPS        *int64 `json:"bps"`
	FixedMinor int64  `json:"fixed_minor"`
}

// Config holds the runtime configuration shared by cmd/api and cmd/worker.
type Config struct {
	DatabaseURL                   string
	HTTPAddr                      string
	AuthIssuer                    string
	AuthAudience                  string
	AuthJWKSURL                   string
	AuthDevMode                   bool
	DefaultProviderID             string
	ProvidersJSON                 string
	StubAuthorizeOutcome          string
	StubCaptureOutcome            string
	StubCancelOutcome             string
	StubFailureClass              string
	StubAuthorizeDelay            time.Duration
	StubStateFile                 string
	StubCrashAfterAuthorize       bool
	IdempotencyWaitTimeout        time.Duration
	IdempotencyLease              time.Duration
	RecoveryInterval              time.Duration
	RecoveryBatchSize             int
	RecoveryLease                 time.Duration
	RecoveryRetryDelay            time.Duration
	ReconciliationInterval        time.Duration
	ReconciliationBatchSize       int
	KafkaBrokers                  []string
	EventConsumers                []string
	OutboxRelayInterval           time.Duration
	OutboxRelayBatchSize          int
	OutboxRelayBaseBackoff        time.Duration
	OutboxRelayMaxBackoff         time.Duration
	WebhookEncryptionKey          string
	WebhookAllowPrivate           bool
	WebhookDispatchInterval       time.Duration
	WebhookDispatchBatch          int
	WebhookMaxAttempts            int
	WebhookBaseBackoff            time.Duration
	WebhookMaxBackoff             time.Duration
	RateLimitTenantRequests       int
	RateLimitAPIKeyRequests       int
	RateLimitWindow               time.Duration
	RoutingHealthWindow           time.Duration
	RoutingBreakerFailures        int
	RoutingBreakerOpen            time.Duration
	RoutingDefaultSuccess         float64
	RoutingDefaultLatencyMS       int
	ProviderRetryMaxAttempts      int
	ProviderRetryBaseDelay        time.Duration
	ProviderRetryMaxDelay         time.Duration
	ProviderBreakerHalfOpenCalls  int
	ProviderBulkheadMaxConcurrent int
	ProviderBulkheadMaxWait       time.Duration
	WorkersMaxGoroutines          int
	CaptureFeeBPS                 int64
	CaptureFeeFixedMinor          int64
	CaptureFeeOverrides           []CaptureFeeOverride
	InstanceID                    string
	AutoMigrate                   bool
	LogLevel                      string
	OTLPEndpoint                  string
	WorkerMetricsAddr             string
	ProfileAddr                   string
	ShutdownTimeout               time.Duration
}

// FromEnv reads configuration from NEXO_* environment variables.
func FromEnv() (Config, error) {
	cfg := Config{
		DatabaseURL:                   getenv("NEXO_DATABASE_URL", "postgres://nexo:nexo@localhost:5432/nexo?sslmode=disable"),
		HTTPAddr:                      getenv("NEXO_HTTP_ADDR", ":8080"),
		AuthIssuer:                    getenv("NEXO_AUTH_ISSUER", "nexo-dev"),
		AuthAudience:                  getenv("NEXO_AUTH_AUDIENCE", "nexo-api"),
		AuthJWKSURL:                   getenv("NEXO_AUTH_JWKS_URL", ""),
		DefaultProviderID:             getenv("NEXO_DEFAULT_PROVIDER_ID", ""),
		ProvidersJSON:                 getenv("NEXO_PROVIDERS", ""),
		StubAuthorizeOutcome:          getenv("NEXO_STUB_AUTHORIZE_OUTCOME", "SUCCEEDED"),
		StubCaptureOutcome:            getenv("NEXO_STUB_CAPTURE_OUTCOME", "SUCCEEDED"),
		StubCancelOutcome:             getenv("NEXO_STUB_CANCEL_OUTCOME", "SUCCEEDED"),
		StubFailureClass:              getenv("NEXO_STUB_FAILURE_CLASS", "DECLINED"),
		StubStateFile:                 getenv("NEXO_STUB_STATE_FILE", ""),
		InstanceID:                    getenv("NEXO_INSTANCE_ID", "nexo-local"),
		LogLevel:                      getenv("NEXO_LOG_LEVEL", "info"),
		OTLPEndpoint:                  os.Getenv("OTLP_ENDPOINT"),
		WorkerMetricsAddr:             getenv("NEXO_WORKER_METRICS_ADDR", ""),
		ProfileAddr:                   getenv("NEXO_PROFILE_ADDR", ""),
		ShutdownTimeout:               10 * time.Second,
		IdempotencyWaitTimeout:        5 * time.Second,
		IdempotencyLease:              60 * time.Second,
		RecoveryInterval:              5 * time.Second,
		RecoveryBatchSize:             50,
		RecoveryLease:                 30 * time.Second,
		RecoveryRetryDelay:            5 * time.Second,
		ReconciliationInterval:        1 * time.Second,
		ReconciliationBatchSize:       10,
		EventConsumers:                []string{"payment-projection", "webhook-dispatcher"},
		OutboxRelayInterval:           1 * time.Second,
		OutboxRelayBatchSize:          50,
		OutboxRelayBaseBackoff:        1 * time.Second,
		OutboxRelayMaxBackoff:         5 * time.Minute,
		WebhookDispatchInterval:       500 * time.Millisecond,
		WebhookDispatchBatch:          20,
		WebhookMaxAttempts:            5,
		WebhookBaseBackoff:            200 * time.Millisecond,
		WebhookMaxBackoff:             time.Minute,
		RateLimitTenantRequests:       600,
		RateLimitAPIKeyRequests:       0,
		RateLimitWindow:               60 * time.Second,
		RoutingHealthWindow:           5 * time.Minute,
		RoutingBreakerFailures:        5,
		RoutingBreakerOpen:            30 * time.Second,
		RoutingDefaultSuccess:         1,
		RoutingDefaultLatencyMS:       0,
		ProviderRetryMaxAttempts:      2,
		ProviderRetryBaseDelay:        50 * time.Millisecond,
		ProviderRetryMaxDelay:         500 * time.Millisecond,
		ProviderBreakerHalfOpenCalls:  1,
		ProviderBulkheadMaxConcurrent: 10,
		ProviderBulkheadMaxWait:       100 * time.Millisecond,
		WorkersMaxGoroutines:          4,
		CaptureFeeBPS:                 300,
		CaptureFeeFixedMinor:          0,
	}

	auto, err := strconv.ParseBool(getenv("NEXO_AUTO_MIGRATE", "true"))
	if err != nil {
		return Config{}, fmt.Errorf("NEXO_AUTO_MIGRATE: %w", err)
	}
	cfg.AutoMigrate = auto

	crash, err := strconv.ParseBool(getenv("NEXO_STUB_CRASH_AFTER_AUTHORIZE", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("NEXO_STUB_CRASH_AFTER_AUTHORIZE: %w", err)
	}
	cfg.StubCrashAfterAuthorize = crash
	cfg.WebhookEncryptionKey = os.Getenv("NEXO_WEBHOOK_ENCRYPTION_KEY")
	allowPrivate, err := strconv.ParseBool(getenv("NEXO_WEBHOOK_ALLOW_PRIVATE", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("NEXO_WEBHOOK_ALLOW_PRIVATE: %w", err)
	}
	cfg.WebhookAllowPrivate = allowPrivate

	devMode := cfg.AuthJWKSURL == ""
	if raw, ok := os.LookupEnv("NEXO_AUTH_DEV_MODE"); ok && raw != "" {
		devMode, err = strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("NEXO_AUTH_DEV_MODE: %w", err)
		}
	}
	cfg.AuthDevMode = devMode

	if cfg.RecoveryBatchSize, err = intEnv("NEXO_RECOVERY_BATCH_SIZE", cfg.RecoveryBatchSize); err != nil {
		return Config{}, err
	}
	if cfg.ReconciliationBatchSize, err = intEnv("NEXO_RECONCILIATION_BATCH_SIZE", cfg.ReconciliationBatchSize); err != nil {
		return Config{}, err
	}
	if cfg.OutboxRelayBatchSize, err = intEnv("NEXO_OUTBOX_RELAY_BATCH_SIZE", cfg.OutboxRelayBatchSize); err != nil {
		return Config{}, err
	}
	if raw := os.Getenv("NEXO_KAFKA_BROKERS"); raw != "" {
		for _, broker := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(broker); trimmed != "" {
				cfg.KafkaBrokers = append(cfg.KafkaBrokers, trimmed)
			}
		}
	}
	if raw := os.Getenv("NEXO_EVENT_CONSUMERS"); raw != "" {
		cfg.EventConsumers = nil
		for _, name := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				cfg.EventConsumers = append(cfg.EventConsumers, trimmed)
			}
		}
	}
	if cfg.RateLimitTenantRequests, err = intEnv("NEXO_RATE_LIMIT_REQUESTS", cfg.RateLimitTenantRequests); err != nil {
		return Config{}, err
	}
	if cfg.RateLimitAPIKeyRequests, err = optionalPositiveIntEnv("NEXO_RATE_LIMIT_API_KEY_REQUESTS", cfg.RateLimitAPIKeyRequests); err != nil {
		return Config{}, err
	}
	if cfg.CaptureFeeBPS, err = nonNegativeInt64Env("NEXO_CAPTURE_FEE_BPS", cfg.CaptureFeeBPS); err != nil {
		return Config{}, err
	}
	if cfg.CaptureFeeBPS > 10000 {
		return Config{}, fmt.Errorf("NEXO_CAPTURE_FEE_BPS: must be between 0 and 10000")
	}
	if cfg.CaptureFeeFixedMinor, err = nonNegativeInt64Env("NEXO_CAPTURE_FEE_FIXED_MINOR", cfg.CaptureFeeFixedMinor); err != nil {
		return Config{}, err
	}
	if raw := os.Getenv("NEXO_CAPTURE_FEE_OVERRIDES"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.CaptureFeeOverrides); err != nil {
			return Config{}, fmt.Errorf("NEXO_CAPTURE_FEE_OVERRIDES: %w", err)
		}
		for i, override := range cfg.CaptureFeeOverrides {
			if override.BPS == nil {
				return Config{}, fmt.Errorf("NEXO_CAPTURE_FEE_OVERRIDES[%d]: bps is required", i)
			}
			if *override.BPS < 0 || *override.BPS > 10000 {
				return Config{}, fmt.Errorf("NEXO_CAPTURE_FEE_OVERRIDES[%d]: bps must be between 0 and 10000", i)
			}
			if override.FixedMinor < 0 {
				return Config{}, fmt.Errorf("NEXO_CAPTURE_FEE_OVERRIDES[%d]: fixed_minor cannot be negative", i)
			}
		}
	}

	if cfg.ShutdownTimeout, err = durationMillisEnv("NEXO_SHUTDOWN_TIMEOUT_MS", cfg.ShutdownTimeout, false); err != nil {
		return Config{}, err
	}
	if cfg.IdempotencyWaitTimeout, err = durationMillisEnv("NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS", cfg.IdempotencyWaitTimeout, false); err != nil {
		return Config{}, err
	}
	if cfg.StubAuthorizeDelay, err = durationMillisEnv("NEXO_STUB_AUTHORIZE_DELAY_MS", 0, true); err != nil {
		return Config{}, err
	}
	if cfg.IdempotencyLease, err = durationMillisEnv("NEXO_IDEMPOTENCY_LEASE_MS", cfg.IdempotencyLease, false); err != nil {
		return Config{}, err
	}
	if cfg.RecoveryInterval, err = durationMillisEnv("NEXO_RECOVERY_INTERVAL_MS", cfg.RecoveryInterval, false); err != nil {
		return Config{}, err
	}
	if cfg.RecoveryLease, err = durationMillisEnv("NEXO_RECOVERY_LEASE_MS", cfg.RecoveryLease, false); err != nil {
		return Config{}, err
	}
	if cfg.RecoveryRetryDelay, err = durationMillisEnv("NEXO_RECOVERY_RETRY_DELAY_MS", cfg.RecoveryRetryDelay, false); err != nil {
		return Config{}, err
	}
	if cfg.ReconciliationInterval, err = durationMillisEnv("NEXO_RECONCILIATION_INTERVAL_MS", cfg.ReconciliationInterval, false); err != nil {
		return Config{}, err
	}
	if cfg.OutboxRelayInterval, err = durationMillisEnv("NEXO_OUTBOX_RELAY_INTERVAL_MS", cfg.OutboxRelayInterval, false); err != nil {
		return Config{}, err
	}
	if cfg.OutboxRelayBaseBackoff, err = durationMillisEnv("NEXO_OUTBOX_RELAY_BASE_BACKOFF_MS", cfg.OutboxRelayBaseBackoff, false); err != nil {
		return Config{}, err
	}
	if cfg.OutboxRelayMaxBackoff, err = durationMillisEnv("NEXO_OUTBOX_RELAY_MAX_BACKOFF_MS", cfg.OutboxRelayMaxBackoff, false); err != nil {
		return Config{}, err
	}
	if cfg.WebhookDispatchInterval, err = durationMillisEnv("NEXO_WEBHOOK_DISPATCH_INTERVAL_MS", cfg.WebhookDispatchInterval, false); err != nil {
		return Config{}, err
	}
	if cfg.WebhookBaseBackoff, err = durationMillisEnv("NEXO_WEBHOOK_BASE_BACKOFF_MS", cfg.WebhookBaseBackoff, false); err != nil {
		return Config{}, err
	}
	if cfg.WebhookMaxBackoff, err = durationMillisEnv("NEXO_WEBHOOK_MAX_BACKOFF_MS", cfg.WebhookMaxBackoff, false); err != nil {
		return Config{}, err
	}
	if cfg.WebhookDispatchBatch, err = intEnv("NEXO_WEBHOOK_DISPATCH_BATCH", cfg.WebhookDispatchBatch); err != nil {
		return Config{}, err
	}
	if cfg.WebhookMaxAttempts, err = intEnv("NEXO_WEBHOOK_MAX_ATTEMPTS", cfg.WebhookMaxAttempts); err != nil {
		return Config{}, err
	}
	if cfg.RateLimitWindow, err = durationMillisEnv("NEXO_RATE_LIMIT_WINDOW_MS", cfg.RateLimitWindow, false); err != nil {
		return Config{}, err
	}
	if cfg.RoutingHealthWindow, err = durationMillisEnv("NEXO_ROUTING_HEALTH_WINDOW_MS", cfg.RoutingHealthWindow, false); err != nil {
		return Config{}, err
	}
	if cfg.RoutingBreakerOpen, err = durationMillisEnv("NEXO_ROUTING_BREAKER_OPEN_MS", cfg.RoutingBreakerOpen, false); err != nil {
		return Config{}, err
	}
	if cfg.RoutingBreakerFailures, err = nonNegativeIntEnv("NEXO_ROUTING_BREAKER_FAILURES", cfg.RoutingBreakerFailures); err != nil {
		return Config{}, err
	}
	if cfg.RoutingDefaultSuccess, err = successRateEnv("NEXO_ROUTING_DEFAULT_SUCCESS_RATE", cfg.RoutingDefaultSuccess); err != nil {
		return Config{}, err
	}
	if cfg.RoutingDefaultLatencyMS, err = nonNegativeIntEnv("NEXO_ROUTING_DEFAULT_LATENCY_P95_MS", cfg.RoutingDefaultLatencyMS); err != nil {
		return Config{}, err
	}
	if cfg.ProviderRetryMaxAttempts, err = intEnv("NEXO_PROVIDER_RETRY_MAX_ATTEMPTS", cfg.ProviderRetryMaxAttempts); err != nil {
		return Config{}, err
	}
	if cfg.ProviderRetryBaseDelay, err = durationMillisEnv("NEXO_PROVIDER_RETRY_BASE_DELAY_MS", cfg.ProviderRetryBaseDelay, true); err != nil {
		return Config{}, err
	}
	if cfg.ProviderRetryMaxDelay, err = durationMillisEnv("NEXO_PROVIDER_RETRY_MAX_DELAY_MS", cfg.ProviderRetryMaxDelay, true); err != nil {
		return Config{}, err
	}
	if cfg.ProviderBreakerHalfOpenCalls, err = intEnv("NEXO_PROVIDER_BREAKER_HALF_OPEN_MAX_CALLS", cfg.ProviderBreakerHalfOpenCalls); err != nil {
		return Config{}, err
	}
	if cfg.ProviderBulkheadMaxConcurrent, err = intEnv("NEXO_PROVIDER_BULKHEAD_MAX_CONCURRENT", cfg.ProviderBulkheadMaxConcurrent); err != nil {
		return Config{}, err
	}
	if cfg.ProviderBulkheadMaxWait, err = durationMillisEnv("NEXO_PROVIDER_BULKHEAD_MAX_WAIT_MS", cfg.ProviderBulkheadMaxWait, true); err != nil {
		return Config{}, err
	}
	if cfg.WorkersMaxGoroutines, err = intEnv("NEXO_WORKERS_MAX_GOROUTINES", cfg.WorkersMaxGoroutines); err != nil {
		return Config{}, err
	}

	if cfg.AuthIssuer == "" || cfg.AuthAudience == "" {
		return Config{}, fmt.Errorf("NEXO_AUTH_ISSUER and NEXO_AUTH_AUDIENCE must not be empty")
	}
	if cfg.AuthDevMode && cfg.AuthJWKSURL != "" {
		return Config{}, fmt.Errorf("NEXO_AUTH_DEV_MODE cannot be true when NEXO_AUTH_JWKS_URL is set")
	}
	if !cfg.AuthDevMode && cfg.AuthJWKSURL == "" {
		return Config{}, fmt.Errorf("NEXO_AUTH_JWKS_URL is required when NEXO_AUTH_DEV_MODE is false")
	}
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("NEXO_DATABASE_URL must not be empty")
	}
	if cfg.InstanceID == "" {
		return Config{}, fmt.Errorf("NEXO_INSTANCE_ID must not be empty")
	}
	if cfg.RecoveryBatchSize <= 0 {
		return Config{}, fmt.Errorf("NEXO_RECOVERY_BATCH_SIZE must be positive")
	}
	if cfg.ReconciliationBatchSize <= 0 {
		return Config{}, fmt.Errorf("NEXO_RECONCILIATION_BATCH_SIZE must be positive")
	}
	if cfg.OutboxRelayBatchSize <= 0 {
		return Config{}, fmt.Errorf("NEXO_OUTBOX_RELAY_BATCH_SIZE must be positive")
	}
	return cfg, nil
}

func intEnv(key string, fallback int) (int, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s: invalid value %q", key, raw)
	}
	return value, nil
}

func nonNegativeInt64Env(key string, fallback int64) (int64, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s: invalid value %q", key, raw)
	}
	return value, nil
}

func nonNegativeIntEnv(key string, fallback int) (int, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s: invalid value %q", key, raw)
	}
	return value, nil
}

func successRateEnv(key string, fallback float64) (float64, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value < 0 || value > 1 {
		return 0, fmt.Errorf("%s: invalid value %q", key, raw)
	}
	return value, nil
}

func optionalPositiveIntEnv(key string, fallback int) (int, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s: invalid value %q", key, raw)
	}
	return value, nil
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
