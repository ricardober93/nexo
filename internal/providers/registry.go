package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
)

// ErrUnknownProvider is returned when a provider id is not registered.
var ErrUnknownProvider = errors.New("unknown provider")

// ProviderConfig is one entry of the providers configuration.
type ProviderConfig struct {
	ID           string       `json:"id"`
	BaseURL      string       `json:"base_url"`
	TimeoutMS    int          `json:"timeout_ms"`
	Capabilities Capabilities `json:"capabilities"`
}

// ParseProviderConfigs decodes the JSON array of provider configurations.
func ParseProviderConfigs(raw string) ([]ProviderConfig, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var configs []ProviderConfig
	if err := dec.Decode(&configs); err != nil {
		return nil, fmt.Errorf("providers: decode config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("providers: config must contain a single JSON array")
	}
	return configs, nil
}

type registryEntry struct {
	config  ProviderConfig
	gateway *HTTPGateway
}

// Registry holds the configured providers and their HTTP gateways.
type Registry struct {
	entries map[string]registryEntry
	order   []string
}

// NewRegistry validates provider configurations and builds their gateways.
func NewRegistry(configs []ProviderConfig) (*Registry, error) {
	if len(configs) == 0 {
		return nil, errors.New("providers: at least one provider is required")
	}
	registry := &Registry{
		entries: make(map[string]registryEntry, len(configs)),
		order:   make([]string, 0, len(configs)),
	}
	for _, cfg := range configs {
		normalized, err := normalizeProviderConfig(cfg)
		if err != nil {
			return nil, err
		}
		if _, exists := registry.entries[normalized.ID]; exists {
			return nil, fmt.Errorf("providers: duplicate provider %q", normalized.ID)
		}
		gateway, err := NewHTTPGateway(normalized)
		if err != nil {
			return nil, err
		}
		registry.entries[normalized.ID] = registryEntry{config: normalized, gateway: gateway}
		registry.order = append(registry.order, normalized.ID)
	}
	return registry, nil
}

// Gateway returns the gateway bound to providerID.
func (r *Registry) Gateway(providerID string) (Gateway, error) {
	entry, ok := r.entries[providerID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	return entry.gateway, nil
}

// Capabilities returns the configured capabilities of providerID.
func (r *Registry) Capabilities(ctx context.Context, providerID string) (Capabilities, error) {
	if err := ctx.Err(); err != nil {
		return Capabilities{}, err
	}
	entry, ok := r.entries[providerID]
	if !ok {
		return Capabilities{}, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	return copyCapabilities(entry.config.Capabilities), nil
}

// List returns the configured capabilities of every provider in config order.
func (r *Registry) List(ctx context.Context) ([]Capabilities, error) {
	out := make([]Capabilities, 0, len(r.order))
	for _, providerID := range r.order {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entry := r.entries[providerID]
		out = append(out, copyCapabilities(entry.config.Capabilities))
	}
	return out, nil
}

// Authorize delegates to the gateway of the requested provider.
func (r *Registry) Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error) {
	g, err := r.Gateway(req.ProviderID)
	if err != nil {
		return OperationResult{}, err
	}
	return g.Authorize(ctx, req)
}

// Capture delegates to the gateway of the requested provider.
func (r *Registry) Capture(ctx context.Context, req CaptureRequest) (OperationResult, error) {
	g, err := r.Gateway(req.ProviderID)
	if err != nil {
		return OperationResult{}, err
	}
	return g.Capture(ctx, req)
}

// Cancel delegates to the gateway of the requested provider.
func (r *Registry) Cancel(ctx context.Context, req CancelRequest) (OperationResult, error) {
	g, err := r.Gateway(req.ProviderID)
	if err != nil {
		return OperationResult{}, err
	}
	return g.Cancel(ctx, req)
}

// Refund delegates to the gateway of the requested provider.
func (r *Registry) Refund(ctx context.Context, req RefundRequest) (OperationResult, error) {
	g, err := r.Gateway(req.ProviderID)
	if err != nil {
		return OperationResult{}, err
	}
	return g.Refund(ctx, req)
}

// GetStatus delegates to the gateway of the requested provider.
func (r *Registry) GetStatus(ctx context.Context, req StatusRequest) (OperationResult, error) {
	g, err := r.Gateway(req.ProviderID)
	if err != nil {
		return OperationResult{}, err
	}
	return g.GetStatus(ctx, req)
}

// MultiGateway implements Gateway and StatementClient by dispatching each
// request to the gateway of the requested provider.
type MultiGateway struct {
	registry          *Registry
	defaultProviderID string
}

// NewMultiGateway builds a multi-provider gateway over a registry.
func NewMultiGateway(registry *Registry, defaultProviderID string) *MultiGateway {
	return &MultiGateway{registry: registry, defaultProviderID: defaultProviderID}
}

func (m *MultiGateway) Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error) {
	return m.registry.Authorize(ctx, req)
}
func (m *MultiGateway) Capture(ctx context.Context, req CaptureRequest) (OperationResult, error) {
	return m.registry.Capture(ctx, req)
}
func (m *MultiGateway) Cancel(ctx context.Context, req CancelRequest) (OperationResult, error) {
	return m.registry.Cancel(ctx, req)
}
func (m *MultiGateway) Refund(ctx context.Context, req RefundRequest) (OperationResult, error) {
	return m.registry.Refund(ctx, req)
}
func (m *MultiGateway) GetStatus(ctx context.Context, req StatusRequest) (OperationResult, error) {
	return m.registry.GetStatus(ctx, req)
}
func (m *MultiGateway) Capabilities(ctx context.Context) (Capabilities, error) {
	return m.registry.Capabilities(ctx, m.defaultProviderID)
}
func (m *MultiGateway) Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error) {
	return m.registry.Statement(ctx, providerID, from, to)
}

var (
	_ Gateway         = (*MultiGateway)(nil)
	_ StatementClient = (*MultiGateway)(nil)
)

// Statement implements StatementClient against the selected provider.
func (r *Registry) Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error) {
	entry, ok := r.entries[providerID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	return entry.gateway.Statement(ctx, providerID, from, to)
}

func normalizeProviderConfig(cfg ProviderConfig) (ProviderConfig, error) {
	cfg.ID = strings.TrimSpace(cfg.ID)
	if cfg.ID == "" {
		return ProviderConfig{}, errors.New("providers: provider id is required")
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return ProviderConfig{}, err
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.TimeoutMS < 0 {
		return ProviderConfig{}, fmt.Errorf("providers: %s has invalid timeout_ms %d", cfg.ID, cfg.TimeoutMS)
	}
	if cfg.TimeoutMS == 0 {
		cfg.TimeoutMS = int(defaultHTTPTimeout / time.Millisecond)
	}
	if cfg.Capabilities.ProviderID == "" {
		cfg.Capabilities.ProviderID = cfg.ID
	}
	if cfg.Capabilities.ProviderID != cfg.ID {
		return ProviderConfig{}, fmt.Errorf("providers: %s capabilities provider_id %q does not match", cfg.ID, cfg.Capabilities.ProviderID)
	}
	if err := validateCapabilities(cfg.ID, cfg.Capabilities); err != nil {
		return ProviderConfig{}, err
	}
	cfg.Capabilities = copyCapabilities(cfg.Capabilities)
	return cfg, nil
}

func validateBaseURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("providers: base_url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("providers: invalid base_url %q: %w", raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("providers: base_url must use http or https: %q", raw)
	}
	if parsed.Host == "" {
		return fmt.Errorf("providers: base_url requires a host: %q", raw)
	}
	return nil
}

func validateCapabilities(providerID string, caps Capabilities) error {
	if len(caps.Currencies) == 0 {
		return fmt.Errorf("providers: %s capabilities require at least one currency", providerID)
	}
	seenCurrencies := make(map[string]bool, len(caps.Currencies))
	for _, currency := range caps.Currencies {
		if !isCurrencyCode(currency) {
			return fmt.Errorf("providers: %s capabilities have invalid currency %q", providerID, currency)
		}
		if seenCurrencies[currency] {
			return fmt.Errorf("providers: %s capabilities have duplicate currency %q", providerID, currency)
		}
		seenCurrencies[currency] = true
	}
	if len(caps.Operations) == 0 {
		return fmt.Errorf("providers: %s capabilities require at least one operation", providerID)
	}
	seenOperations := make(map[string]bool, len(caps.Operations))
	for _, operation := range caps.Operations {
		if !isKnownOperation(operation) {
			return fmt.Errorf("providers: %s capabilities have invalid operation %q", providerID, operation)
		}
		if seenOperations[operation] {
			return fmt.Errorf("providers: %s capabilities have duplicate operation %q", providerID, operation)
		}
		seenOperations[operation] = true
	}
	for _, mandatory := range []string{OperationAuthorize, OperationCapture, OperationCancel} {
		if !seenOperations[mandatory] {
			return fmt.Errorf("providers: %s capabilities require operation %s", providerID, mandatory)
		}
	}
	if caps.MinAmountMinor <= 0 || caps.MaxAmountMinor <= 0 || caps.MaxAmountMinor < caps.MinAmountMinor {
		return fmt.Errorf("providers: %s capabilities have invalid amount range [%d, %d]", providerID, caps.MinAmountMinor, caps.MaxAmountMinor)
	}
	if caps.CostFixedMinor < 0 || caps.CostBps < 0 || caps.CostBps > 10000 {
		return fmt.Errorf("providers: %s capabilities have invalid cost fixed=%d bps=%d", providerID, caps.CostFixedMinor, caps.CostBps)
	}
	return nil
}

func isCurrencyCode(currency string) bool {
	if len(currency) != 3 {
		return false
	}
	for _, r := range currency {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

func isKnownOperation(operation string) bool {
	switch operation {
	case OperationAuthorize, OperationCapture, OperationCancel, OperationRefund:
		return true
	default:
		return false
	}
}

func copyCapabilities(caps Capabilities) Capabilities {
	caps.Currencies = append([]string(nil), caps.Currencies...)
	caps.Operations = append([]string(nil), caps.Operations...)
	return caps
}

var _ StatementClient = (*Registry)(nil)
