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
		policy, err := s.policies.ActivePolicy(ctx, cmd.TenantID)
		if errors.Is(err, ErrPolicyNotFound) {
			now := s.clock.Now().UTC()
			policy = domain.Policy{
				ID: s.ids.NewID("rpol"), TenantID: cmd.TenantID, Version: 1, Status: domain.PolicyActive,
				Strategy: domain.StrategyCost, CreatedAt: now, ActivatedAt: &now,
			}
			if err := s.policies.CreatePolicy(ctx, policy); err != nil {
				return err
			}
		} else if err != nil {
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
