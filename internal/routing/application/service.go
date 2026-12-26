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
	var decision domain.Decision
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
		if err != nil && !errors.Is(err, domain.ErrNoEligibleProviders) {
			return err
		}
		if saveErr := s.decisions.Save(ctx, cmd.TenantID, cmd.PaymentID, decision, s.clock.Now().UTC()); saveErr != nil {
			return saveErr
		}
		if errors.Is(err, domain.ErrNoEligibleProviders) {
			return fmt.Errorf("%w: %s", ErrNoEligibleProviders, decision.Explanation)
		}
		return nil
	})
	if err != nil {
		return decision, err
	}
	return decision, nil
}

func (s *RoutingService) ensureActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	policy, err := s.policies.ActivePolicy(ctx, tenantID)
	if errors.Is(err, ErrPolicyNotFound) {
		now := s.clock.Now().UTC()
		policy = domain.Policy{
			ID: s.ids.NewID("rpol"), TenantID: tenantID, Version: 1, Status: domain.PolicyActive,
			Strategy: domain.StrategyCost, CreatedAt: now, ActivatedAt: &now,
		}
		if err := s.policies.CreatePolicy(ctx, policy); err != nil {
			return domain.Policy{}, err
		}
		return policy, nil
	}
	return policy, err
}

// CreatePolicyCommand creates a DRAFT routing policy version.
type CreatePolicyCommand struct {
	TenantID         string
	Strategy         domain.Strategy
	AllowedProviders []string
	MinSuccessRate   float64
	MaxLatencyP95Ms  int
	CopyFrom         string
}

// CreateDraft validates and persists a new DRAFT policy version.
func (s *RoutingService) CreateDraft(ctx context.Context, cmd CreatePolicyCommand) (domain.Policy, error) {
	if cmd.TenantID == "" {
		return domain.Policy{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	strategy := domain.Strategy(strings.ToUpper(strings.TrimSpace(string(cmd.Strategy))))
	if strategy == "" {
		strategy = domain.StrategyCost
	}
	if strategy != domain.StrategyCost && strategy != domain.StrategyLatency && strategy != domain.StrategySuccessRate {
		return domain.Policy{}, fmt.Errorf("%w: unsupported strategy %q", domain.ErrInvalidArgument, cmd.Strategy)
	}
	if cmd.MinSuccessRate < 0 || cmd.MinSuccessRate > 1 {
		return domain.Policy{}, fmt.Errorf("%w: min_success_rate must be between 0 and 1", domain.ErrInvalidArgument)
	}
	if cmd.MaxLatencyP95Ms < 0 {
		return domain.Policy{}, fmt.Errorf("%w: max_latency_p95_ms cannot be negative", domain.ErrInvalidArgument)
	}
	var created domain.Policy
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		policy := domain.Policy{
			TenantID: cmd.TenantID, Status: domain.PolicyDraft, Strategy: strategy,
			AllowedProviders: append([]string(nil), cmd.AllowedProviders...),
			MinSuccessRate:   cmd.MinSuccessRate, MaxLatencyP95Ms: cmd.MaxLatencyP95Ms,
		}
		if strings.TrimSpace(cmd.CopyFrom) != "" {
			source, err := s.policies.GetPolicy(ctx, cmd.TenantID, cmd.CopyFrom)
			if err != nil {
				return err
			}
			policy.Strategy = source.Strategy
			policy.AllowedProviders = source.AllowedProviders
			policy.MinSuccessRate = source.MinSuccessRate
			policy.MaxLatencyP95Ms = source.MaxLatencyP95Ms
			if cmd.Strategy != "" {
				policy.Strategy = strategy
			}
			if len(cmd.AllowedProviders) > 0 {
				policy.AllowedProviders = cmd.AllowedProviders
			}
			if cmd.MinSuccessRate > 0 {
				policy.MinSuccessRate = cmd.MinSuccessRate
			}
			if cmd.MaxLatencyP95Ms > 0 {
				policy.MaxLatencyP95Ms = cmd.MaxLatencyP95Ms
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
