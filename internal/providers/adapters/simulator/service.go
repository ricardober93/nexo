package simulator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

// DefaultProviderConfig returns the standard configuration of a simulated
// provider. A fourth provider only needs an ID to join the contract.
func DefaultProviderConfig(id string, defaultLatency time.Duration) ProviderConfig {
	return ProviderConfig{
		ID:              id,
		Currencies:      []string{"EUR", "USD"},
		Operations:      []Operation{OperationAuthorize, OperationCapture, OperationCancel, OperationRefund},
		MinAmountMinor:  1,
		MaxAmountMinor:  1_000_000_000_000,
		ReferencePrefix: id,
		DefaultLatency:  defaultLatency,
	}
}

// Service implements the state machine of the simulated providers.
type Service struct {
	store     Store
	providers map[string]ProviderConfig
}

// NewService validates the provider configurations and builds the simulator.
func NewService(store Store, configs []ProviderConfig) (*Service, error) {
	if store == nil {
		return nil, errors.New("simulator: store is required")
	}
	if len(configs) == 0 {
		return nil, errors.New("simulator: at least one provider is required")
	}
	byID := make(map[string]ProviderConfig, len(configs))
	for _, cfg := range configs {
		if cfg.ID == "" {
			return nil, errors.New("simulator: provider id is required")
		}
		if _, exists := byID[cfg.ID]; exists {
			return nil, fmt.Errorf("simulator: duplicate provider %q", cfg.ID)
		}
		if cfg.ReferencePrefix == "" {
			cfg.ReferencePrefix = cfg.ID
		}
		if err := validateProviderConfig(cfg); err != nil {
			return nil, err
		}
		byID[cfg.ID] = cfg
	}
	return &Service{store: store, providers: byID}, nil
}

func validateProviderConfig(cfg ProviderConfig) error {
	if len(cfg.Currencies) == 0 {
		return fmt.Errorf("simulator: provider %s requires at least one currency", cfg.ID)
	}
	seenCurrencies := make(map[string]bool, len(cfg.Currencies))
	for _, currency := range cfg.Currencies {
		if !isCurrencyCode(currency) {
			return fmt.Errorf("simulator: provider %s has invalid currency %q", cfg.ID, currency)
		}
		if seenCurrencies[currency] {
			return fmt.Errorf("simulator: provider %s has duplicate currency %q", cfg.ID, currency)
		}
		seenCurrencies[currency] = true
	}
	if len(cfg.Operations) == 0 {
		return fmt.Errorf("simulator: provider %s requires at least one operation", cfg.ID)
	}
	seenOperations := make(map[Operation]bool, len(cfg.Operations))
	for _, operation := range cfg.Operations {
		if !operation.IsValid() {
			return fmt.Errorf("simulator: provider %s has invalid operation %q", cfg.ID, operation)
		}
		if seenOperations[operation] {
			return fmt.Errorf("simulator: provider %s has duplicate operation %q", cfg.ID, operation)
		}
		seenOperations[operation] = true
	}
	if cfg.MinAmountMinor < 0 || cfg.MaxAmountMinor <= 0 || cfg.MaxAmountMinor < cfg.MinAmountMinor {
		return fmt.Errorf("simulator: provider %s has invalid amount range [%d, %d]", cfg.ID, cfg.MinAmountMinor, cfg.MaxAmountMinor)
	}
	if cfg.CostFixedMinor < 0 || cfg.CostBps < 0 || cfg.CostBps > 10000 {
		return fmt.Errorf("simulator: provider %s has invalid cost fixed=%d bps=%d", cfg.ID, cfg.CostFixedMinor, cfg.CostBps)
	}
	if cfg.DefaultLatency < 0 {
		return fmt.Errorf("simulator: provider %s has negative default latency", cfg.ID)
	}
	return nil
}

// Capabilities returns the capabilities of one simulated provider.
func (s *Service) Capabilities(ctx context.Context, providerID string) (providers.Capabilities, error) {
	if err := ctx.Err(); err != nil {
		return providers.Capabilities{}, err
	}
	provider, ok := s.providers[providerID]
	if !ok {
		return providers.Capabilities{}, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	operations := make([]string, 0, len(provider.Operations))
	for _, operation := range provider.Operations {
		operations = append(operations, string(operation))
	}
	return providers.Capabilities{
		ProviderID:     provider.ID,
		Currencies:     append([]string(nil), provider.Currencies...),
		Operations:     operations,
		MinAmountMinor: provider.MinAmountMinor,
		MaxAmountMinor: provider.MaxAmountMinor,
		CostFixedMinor: provider.CostFixedMinor,
		CostBps:        provider.CostBps,
	}, nil
}

// Execute processes an operation idempotently, applying configured latency and
// faults. A replay with the same key and payload returns the stored result
// without consuming faults or creating another operation.
func (s *Service) Execute(ctx context.Context, req Request) (Execution, error) {
	provider, ok := s.providers[req.ProviderID]
	if !ok {
		return Execution{}, fmt.Errorf("%w: %s", ErrUnknownProvider, req.ProviderID)
	}
	if !req.Operation.IsValid() {
		return Execution{}, fmt.Errorf("%w: %s", ErrUnknownOperation, req.Operation)
	}
	if !provider.supports(req.Operation) {
		return Execution{}, fmt.Errorf("%w: %s", ErrUnsupportedOperation, req.Operation)
	}
	if err := validateIdempotencyKey(req.IdempotencyKey); err != nil {
		return Execution{}, err
	}
	if err := validateOperationRequest(provider, req); err != nil {
		return Execution{}, err
	}
	if req.Operation == OperationCancel {
		req.Amount = providers.Amount{MinorUnits: 0, Currency: provider.Currencies[0]}
	}

	hash, err := hashRequest(req)
	if err != nil {
		return Execution{}, err
	}

	existing, err := s.store.GetOperation(ctx, req.ProviderID, req.IdempotencyKey)
	if err == nil {
		if err := ensureSameRequest(existing, req.Operation, hash); err != nil {
			return Execution{}, err
		}
		return Execution{Record: existing}, nil
	}
	if !errors.Is(err, ErrOperationNotFound) {
		return Execution{}, err
	}

	fault, hasFault, err := s.store.ConsumeFault(ctx, req.ProviderID, req.Operation)
	if err != nil {
		return Execution{}, err
	}
	latency := provider.DefaultLatency
	if hasFault && fault.Mode == FaultLatency {
		latency = time.Duration(fault.LatencyMS) * time.Millisecond
	}
	if latency > 0 {
		timer := time.NewTimer(latency)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Execution{}, ctx.Err()
		case <-timer.C:
		}
	}
	if hasFault && fault.Mode == FaultUnavailable {
		return Execution{}, ErrUnavailable
	}

	status := providers.StatusSucceeded
	failureClass := ""
	providerReference := fmt.Sprintf("%s_ref_%s", provider.ReferencePrefix, req.IdempotencyKey)
	dropResponse := false
	if hasFault {
		switch fault.Mode {
		case FaultDecline:
			status = providers.StatusFailed
			failureClass = providers.FailureDeclined
			providerReference = ""
		case FaultDropResponse:
			dropResponse = true
		}
	}

	now := time.Now().UTC()
	rec := OperationRecord{
		ProviderID:        req.ProviderID,
		IdempotencyKey:    req.IdempotencyKey,
		Operation:         req.Operation,
		RequestHash:       hash,
		Amount:            req.Amount,
		Status:            status,
		ProviderReference: providerReference,
		FailureClass:      failureClass,
		PaymentID:         req.PaymentID,
		RefundID:          req.RefundID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	created, err := s.store.CreateOperation(ctx, rec)
	if err != nil {
		return Execution{}, err
	}
	if !created {
		stored, err := s.store.GetOperation(ctx, req.ProviderID, req.IdempotencyKey)
		if err != nil {
			return Execution{}, err
		}
		if err := ensureSameRequest(stored, req.Operation, hash); err != nil {
			return Execution{}, err
		}
		return Execution{Record: stored}, nil
	}
	return Execution{Record: rec, DropResponse: dropResponse}, nil
}

// GetOperation returns the stored result of a previous operation without
// creating any effect.
func (s *Service) GetOperation(ctx context.Context, providerID, idempotencyKey string) (OperationRecord, error) {
	if _, ok := s.providers[providerID]; !ok {
		return OperationRecord{}, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	if err := validateIdempotencyKey(idempotencyKey); err != nil {
		return OperationRecord{}, err
	}
	return s.store.GetOperation(ctx, providerID, idempotencyKey)
}

// SetFault configures a fault for a provider operation.
func (s *Service) SetFault(ctx context.Context, providerID string, operation Operation, mode FaultMode, remaining, latencyMS int) (Fault, error) {
	provider, ok := s.providers[providerID]
	if !ok {
		return Fault{}, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	if !operation.IsValid() {
		return Fault{}, fmt.Errorf("%w: %s", ErrUnknownOperation, operation)
	}
	if !provider.supports(operation) {
		return Fault{}, fmt.Errorf("%w: %s", ErrUnsupportedOperation, operation)
	}
	if !mode.IsValid() {
		return Fault{}, fmt.Errorf("%w: unsupported mode %q", ErrInvalidFault, mode)
	}
	if remaining < 0 {
		return Fault{}, fmt.Errorf("%w: remaining must be zero or positive", ErrInvalidFault)
	}
	if mode == FaultLatency {
		if latencyMS <= 0 {
			return Fault{}, fmt.Errorf("%w: latency_ms must be positive for LATENCY", ErrInvalidFault)
		}
	} else {
		latencyMS = 0
	}
	fault := Fault{
		ProviderID: providerID,
		Operation:  operation,
		Mode:       mode,
		Remaining:  remaining,
		LatencyMS:  latencyMS,
	}
	if err := s.store.UpsertFault(ctx, fault); err != nil {
		return Fault{}, err
	}
	return fault, nil
}

// ClearFault removes the fault of a provider operation.
func (s *Service) ClearFault(ctx context.Context, providerID string, operation Operation) error {
	provider, ok := s.providers[providerID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	if !operation.IsValid() {
		return fmt.Errorf("%w: %s", ErrUnknownOperation, operation)
	}
	if !provider.supports(operation) {
		return fmt.Errorf("%w: %s", ErrUnsupportedOperation, operation)
	}
	return s.store.DeleteFault(ctx, providerID, operation)
}

// Statement returns processed operations in the inclusive [from, to] period.
func (s *Service) Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error) {
	if _, ok := s.providers[providerID]; !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, providerID)
	}
	if from.IsZero() || to.IsZero() {
		return nil, fmt.Errorf("%w: from and to are required", ErrInvalidRequest)
	}
	if to.Before(from) {
		return nil, fmt.Errorf("%w: to must not be before from", ErrInvalidRequest)
	}
	return s.store.Statement(ctx, providerID, from, to)
}

// Ready checks that the simulator can reach its persistent store.
func (s *Service) Ready(ctx context.Context) error {
	return s.store.Ping(ctx)
}

func validateOperationRequest(provider ProviderConfig, req Request) error {
	if req.PaymentID == "" {
		return fmt.Errorf("%w: payment_id is required", ErrInvalidRequest)
	}
	switch req.Operation {
	case OperationAuthorize, OperationCapture:
	case OperationRefund:
		if req.RefundID == "" {
			return fmt.Errorf("%w: refund_id is required", ErrInvalidRequest)
		}
	case OperationCancel:
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrUnknownOperation, req.Operation)
	}
	if !provider.supportsCurrency(req.Amount.Currency) {
		return fmt.Errorf("%w: unsupported currency %q", ErrInvalidRequest, req.Amount.Currency)
	}
	if req.Amount.MinorUnits <= 0 {
		return fmt.Errorf("%w: amount must be positive", ErrInvalidRequest)
	}
	if req.Amount.MinorUnits < provider.MinAmountMinor || req.Amount.MinorUnits > provider.MaxAmountMinor {
		return fmt.Errorf("%w: amount out of range", ErrInvalidRequest)
	}
	return nil
}

func validateIdempotencyKey(key string) error {
	if key == "" {
		return fmt.Errorf("%w: idempotency_key is required", ErrInvalidRequest)
	}
	if len(key) > 255 {
		return fmt.Errorf("%w: idempotency_key is too long", ErrInvalidRequest)
	}
	for _, r := range key {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: idempotency_key has invalid characters", ErrInvalidRequest)
		}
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

type requestPayload struct {
	Operation   string `json:"operation"`
	PaymentID   string `json:"payment_id"`
	Reference   string `json:"reference,omitempty"`
	RefundID    string `json:"refund_id,omitempty"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

func hashRequest(req Request) ([32]byte, error) {
	raw, err := json.Marshal(requestPayload{
		Operation:   string(req.Operation),
		PaymentID:   req.PaymentID,
		Reference:   req.Reference,
		RefundID:    req.RefundID,
		AmountMinor: req.Amount.MinorUnits,
		Currency:    req.Amount.Currency,
	})
	if err != nil {
		return [32]byte{}, fmt.Errorf("marshal simulator request: %w", err)
	}
	return sha256.Sum256(raw), nil
}

func ensureSameRequest(existing OperationRecord, operation Operation, hash [32]byte) error {
	if existing.Operation != operation || existing.RequestHash != hash {
		return ErrIdempotencyConflict
	}
	return nil
}
