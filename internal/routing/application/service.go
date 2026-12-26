package application

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ricardober93/nexo/internal/routing/domain"
)

// Dependencies groups the collaborators of RoutingService.
type Dependencies struct {
	Policies   PolicyRepository
	Decisions  DecisionRepository
	Health     HealthSource
	UnitOfWork UnitOfWork
	Clock      Clock
	IDs        IDGenerator
}

// RoutingService implements deterministic provider routing.
type RoutingService struct {
	policies  PolicyRepository
	decisions DecisionRepository
	health    HealthSource
	uow       UnitOfWork
	clock     Clock
	ids       IDGenerator
}

// NewRoutingService validates dependencies and builds the service.
func NewRoutingService(deps Dependencies) (*RoutingService, error) {
	if deps.Policies == nil || deps.Decisions == nil || deps.Health == nil ||
		deps.UnitOfWork == nil || deps.Clock == nil || deps.IDs == nil {
		return nil, errors.New("routing service: missing dependency")
	}
	return &RoutingService{policies: deps.Policies, decisions: deps.Decisions, health: deps.Health,
		uow: deps.UnitOfWork, clock: deps.Clock, ids: deps.IDs}, nil
}

// RouteCommand requests a provider route for one payment operation.
type RouteCommand struct {
	TenantID           string
	PaymentID          string
	Operation          string
	Amount             domain.Amount
	RequiredOperations []string
}

// Route selects a provider deterministically and persists the explanation.
func (s *RoutingService) Route(ctx context.Context, cmd RouteCommand) (domain.Decision, error) {
	if cmd.TenantID == "" || cmd.PaymentID == "" || cmd.Operation == "" {
		return domain.Decision{}, fmt.Errorf("%w: tenant, payment and operation are required", domain.ErrInvalidArgument)
	}
	var (
		decision   domain.Decision
		noEligible bool
	)
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		policy, err := s.ensureActivePolicy(ctx, cmd.TenantID)
		if err != nil {
			return err
		}
		candidates, err := s.health.Snapshot(ctx, cmd.TenantID, policy.AllowedProviders)
		if err != nil {
			return err
		}
		decision, err = domain.Route(domain.RouteInput{
			TenantID: cmd.TenantID, PaymentID: cmd.PaymentID, Operation: cmd.Operation,
			Amount: cmd.Amount, RequiredOperations: cmd.RequiredOperations, Candidates: candidates,
		}, policy)
		noEligible = errors.Is(err, domain.ErrNoEligibleProviders)
		if err != nil && !noEligible {
			return err
		}
		// Persist the explanation even when no provider is eligible; the
		// transaction must commit so the rejected decision is queryable.
		if saveErr := s.decisions.Save(ctx, cmd.TenantID, cmd.PaymentID, decision, s.clock.Now().UTC()); saveErr != nil {
			return saveErr
		}
		return nil
	})
	if err != nil {
		return decision, err
	}
	if noEligible {
		return decision, fmt.Errorf("%w: %s", ErrNoEligibleProviders, decision.Explanation)
	}
	return decision, nil
}

func (s *RoutingService) ensureActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	policy, err := s.policies.ActivePolicy(ctx, tenantID)
	if errors.Is(err, ErrPolicyNotFound) {
		now := s.clock.Now().UTC()
		defaultPolicy := domain.Policy{
			ID: s.ids.NewID("rpol"), TenantID: tenantID, Version: 1, Status: domain.PolicyActive,
			Strategy: domain.StrategyCost, CreatedAt: now, ActivatedAt: &now,
		}
		return s.policies.EnsureDefaultPolicy(ctx, tenantID, defaultPolicy)
	}
	return policy, err
}

// CreatePolicyCommand creates a DRAFT routing policy version.
type CreatePolicyCommand struct {
	TenantID         string
	Strategy         *domain.Strategy
	AllowedProviders *[]string
	MinSuccessRate   *float64
	MaxLatencyP95Ms  *int
	CopyFrom         string
}

// CreateDraft validates and persists a new DRAFT policy version.
func (s *RoutingService) CreateDraft(ctx context.Context, cmd CreatePolicyCommand) (domain.Policy, error) {
	if cmd.TenantID == "" {
		return domain.Policy{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	strategy, err := normalizeCreateStrategy(cmd.Strategy)
	if err != nil {
		return domain.Policy{}, err
	}
	allowed, err := normalizeAllowedProviders(cmd.AllowedProviders)
	if err != nil {
		return domain.Policy{}, err
	}
	if err := validateThresholds(cmd.MinSuccessRate, cmd.MaxLatencyP95Ms); err != nil {
		return domain.Policy{}, err
	}
	var created domain.Policy
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		policy := domain.Policy{
			TenantID: cmd.TenantID, Status: domain.PolicyDraft, Strategy: strategy,
			AllowedProviders: allowed,
		}
		if cmd.MinSuccessRate != nil {
			policy.MinSuccessRate = *cmd.MinSuccessRate
		}
		if cmd.MaxLatencyP95Ms != nil {
			policy.MaxLatencyP95Ms = *cmd.MaxLatencyP95Ms
		}
		if strings.TrimSpace(cmd.CopyFrom) != "" {
			source, err := s.policies.GetPolicy(ctx, cmd.TenantID, cmd.CopyFrom)
			if err != nil {
				return err
			}
			policy.Strategy = source.Strategy
			policy.AllowedProviders = append([]string(nil), source.AllowedProviders...)
			policy.MinSuccessRate = source.MinSuccessRate
			policy.MaxLatencyP95Ms = source.MaxLatencyP95Ms
			if cmd.Strategy != nil {
				policy.Strategy = strategy
			}
			if cmd.AllowedProviders != nil {
				policy.AllowedProviders = allowed
			}
			if cmd.MinSuccessRate != nil {
				policy.MinSuccessRate = *cmd.MinSuccessRate
			}
			if cmd.MaxLatencyP95Ms != nil {
				policy.MaxLatencyP95Ms = *cmd.MaxLatencyP95Ms
			}
		}
		version, err := s.policies.NextVersion(ctx, cmd.TenantID)
		if err != nil {
			return err
		}
		now := s.clock.Now().UTC()
		policy.ID = s.ids.NewID("rpol")
		policy.Version = version
		policy.CreatedAt = now
		if err := s.policies.CreatePolicy(ctx, policy); err != nil {
			return err
		}
		created = policy
		return nil
	})
	if err != nil {
		return domain.Policy{}, err
	}
	return created, nil
}

// EditPolicyCommand edits a DRAFT policy in place or creates a new DRAFT
// version when the target policy is ACTIVE.
type EditPolicyCommand struct {
	TenantID         string
	PolicyID         string
	Strategy         *domain.Strategy
	AllowedProviders *[]string
	MinSuccessRate   *float64
	MaxLatencyP95Ms  *int
}

// EditPolicy applies changes to a DRAFT policy or forks an ACTIVE policy into
// a new DRAFT version. It returns true when a new version was created.
func (s *RoutingService) EditPolicy(ctx context.Context, cmd EditPolicyCommand) (domain.Policy, bool, error) {
	if cmd.TenantID == "" || cmd.PolicyID == "" {
		return domain.Policy{}, false, fmt.Errorf("%w: tenant and policy are required", domain.ErrInvalidArgument)
	}
	var strategy *domain.Strategy
	if cmd.Strategy != nil {
		normalized := domain.Strategy(strings.ToUpper(strings.TrimSpace(string(*cmd.Strategy))))
		if normalized != domain.StrategyCost && normalized != domain.StrategyLatency && normalized != domain.StrategySuccessRate {
			return domain.Policy{}, false, fmt.Errorf("%w: unsupported strategy %q", domain.ErrInvalidArgument, *cmd.Strategy)
		}
		strategy = &normalized
	}
	allowed, err := normalizeAllowedProviders(cmd.AllowedProviders)
	if err != nil {
		return domain.Policy{}, false, err
	}
	if err := validateThresholds(cmd.MinSuccessRate, cmd.MaxLatencyP95Ms); err != nil {
		return domain.Policy{}, false, err
	}
	var (
		result     domain.Policy
		createdNew bool
	)
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		policy, err := s.policies.GetPolicy(ctx, cmd.TenantID, cmd.PolicyID)
		if err != nil {
			return err
		}
		if policy.Status == domain.PolicyArchived {
			return fmt.Errorf("%w: archived policies cannot be edited", ErrPolicyConflict)
		}
		if strategy != nil {
			policy.Strategy = *strategy
		}
		if cmd.AllowedProviders != nil {
			policy.AllowedProviders = allowed
		}
		if cmd.MinSuccessRate != nil {
			policy.MinSuccessRate = *cmd.MinSuccessRate
		}
		if cmd.MaxLatencyP95Ms != nil {
			policy.MaxLatencyP95Ms = *cmd.MaxLatencyP95Ms
		}
		if policy.Status == domain.PolicyDraft {
			if err := s.policies.UpdatePolicy(ctx, policy); err != nil {
				return err
			}
			result = policy
			return nil
		}
		// Editing an ACTIVE policy creates a new DRAFT version and leaves the
		// active version untouched.
		version, err := s.policies.NextVersion(ctx, cmd.TenantID)
		if err != nil {
			return err
		}
		now := s.clock.Now().UTC()
		next := policy
		next.ID = s.ids.NewID("rpol")
		next.Version = version
		next.Status = domain.PolicyDraft
		next.ActivatedAt = nil
		next.CreatedAt = now
		if err := s.policies.CreatePolicy(ctx, next); err != nil {
			return err
		}
		result = next
		createdNew = true
		return nil
	})
	if err != nil {
		return domain.Policy{}, false, err
	}
	return result, createdNew, nil
}

func normalizeCreateStrategy(strategy *domain.Strategy) (domain.Strategy, error) {
	if strategy == nil || strings.TrimSpace(string(*strategy)) == "" {
		return domain.StrategyCost, nil
	}
	normalized := domain.Strategy(strings.ToUpper(strings.TrimSpace(string(*strategy))))
	if normalized != domain.StrategyCost && normalized != domain.StrategyLatency && normalized != domain.StrategySuccessRate {
		return "", fmt.Errorf("%w: unsupported strategy %q", domain.ErrInvalidArgument, *strategy)
	}
	return normalized, nil
}

func normalizeAllowedProviders(allowed *[]string) ([]string, error) {
	if allowed == nil {
		return nil, nil
	}
	out := make([]string, 0, len(*allowed))
	for _, providerID := range *allowed {
		trimmed := strings.TrimSpace(providerID)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: allowed_providers cannot contain empty values", domain.ErrInvalidArgument)
		}
		out = append(out, trimmed)
	}
	return out, nil
}

func validateThresholds(minSuccessRate *float64, maxLatencyP95Ms *int) error {
	if minSuccessRate != nil && (*minSuccessRate < 0 || *minSuccessRate > 1) {
		return fmt.Errorf("%w: min_success_rate must be between 0 and 1", domain.ErrInvalidArgument)
	}
	if maxLatencyP95Ms != nil && *maxLatencyP95Ms < 0 {
		return fmt.Errorf("%w: max_latency_p95_ms cannot be negative", domain.ErrInvalidArgument)
	}
	return nil
}

// Activate promotes a DRAFT policy to ACTIVE and archives the previous one.
func (s *RoutingService) Activate(ctx context.Context, tenantID, policyID string) (domain.Policy, error) {
	if tenantID == "" || policyID == "" {
		return domain.Policy{}, fmt.Errorf("%w: tenant and policy are required", domain.ErrInvalidArgument)
	}
	var activated domain.Policy
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		policy, err := s.policies.GetPolicy(ctx, tenantID, policyID)
		if err != nil {
			return err
		}
		if policy.Status == domain.PolicyActive {
			activated = policy
			return nil
		}
		if policy.Status != domain.PolicyDraft {
			return fmt.Errorf("%w: only DRAFT policies can be activated", ErrPolicyConflict)
		}
		now := s.clock.Now().UTC()
		if err := s.policies.ArchiveActive(ctx, tenantID, now); err != nil {
			return err
		}
		policy.Status = domain.PolicyActive
		policy.ActivatedAt = &now
		if err := s.policies.UpdatePolicy(ctx, policy); err != nil {
			return err
		}
		activated = policy
		return nil
	})
	if err != nil {
		return domain.Policy{}, err
	}
	return activated, nil
}

// ActivePolicy returns the active policy, creating the default one if needed.
func (s *RoutingService) ActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	if tenantID == "" {
		return domain.Policy{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	var policy domain.Policy
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		policy, getErr = s.ensureActivePolicy(ctx, tenantID)
		return getErr
	})
	if err != nil {
		return domain.Policy{}, err
	}
	return policy, nil
}

// ListPolicies returns policy versions filtered by optional status.
func (s *RoutingService) ListPolicies(ctx context.Context, tenantID, status string) ([]domain.Policy, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	var out []domain.Policy
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var listErr error
		out, listErr = s.policies.ListPolicies(ctx, tenantID, strings.ToUpper(strings.TrimSpace(status)))
		return listErr
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.Policy{}
	}
	return out, nil
}

// ProviderHealth returns the current health snapshot of every configured
// provider for the dashboard. It reads the same health source used by routing.
func (s *RoutingService) ProviderHealth(ctx context.Context, tenantID string) ([]domain.ProviderHealth, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	candidates, err := s.health.Snapshot(ctx, tenantID, nil)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ProviderHealth, 0, len(candidates))
	for _, candidate := range candidates {
		state := candidate.CircuitState
		if state == "" {
			if candidate.CircuitOpen {
				state = "OPEN"
			} else {
				state = "CLOSED"
			}
		}
		reason := "Operacion normal"
		switch state {
		case "OPEN":
			reason = "Circuit breaker abierto por fallos consecutivos del proveedor"
		case "HALF_OPEN":
			reason = "Circuit breaker en semiabierto; esperando llamadas de prueba"
		default:
			if !candidate.Healthy {
				reason = "Proveedor no saludable"
			}
		}
		out = append(out, domain.ProviderHealth{
			ProviderID:       candidate.ProviderID,
			Healthy:          candidate.Healthy,
			BreakerState:     state,
			Reason:           reason,
			SuccessRate:      candidate.SuccessRate,
			LatencyP95Ms:     candidate.LatencyP95Ms,
			MetricsDefaulted: candidate.MetricsDefaulted,
		})
	}
	return out, nil
}

// DecisionForPayment returns the recorded decision of a payment.
func (s *RoutingService) DecisionForPayment(ctx context.Context, tenantID, paymentID string) (domain.Decision, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(paymentID) == "" {
		return domain.Decision{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	var decision domain.Decision
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		decision, getErr = s.decisions.LatestForPayment(ctx, tenantID, paymentID)
		return getErr
	})
	if err != nil {
		return domain.Decision{}, err
	}
	return decision, nil
}
