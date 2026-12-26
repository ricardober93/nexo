// Package postgres implements risk persistence over PostgreSQL using the
// generated sqlc queries.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/risk/adapters/postgres/riskstore"
	"github.com/ricardober93/nexo/internal/risk/application"
	"github.com/ricardober93/nexo/internal/risk/domain"
)

// Store persists risk policies, decisions and reviews.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a risk store over a pgx pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) queries(ctx context.Context) *riskstore.Queries {
	return riskstore.New(postgres.Querier(ctx, s.pool))
}

// ActivePolicy returns the tenant's ACTIVE policy.
func (s *Store) ActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Policy{}, err
	}
	row, err := s.queries(ctx).GetActiveRiskPolicy(ctx, tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Policy{}, application.ErrPolicyNotFound
	}
	if err != nil {
		return domain.Policy{}, fmt.Errorf("get active risk policy: %w", err)
	}
	return toDomainPolicy(row)
}

// EnsureDefaultPolicy inserts a default policy if no active policy exists and
// returns the active policy, making concurrent first authorizations safe.
func (s *Store) EnsureDefaultPolicy(ctx context.Context, tenantID string, p domain.Policy) (domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Policy{}, err
	}
	rules, err := json.Marshal(p.Rules)
	if err != nil {
		return domain.Policy{}, fmt.Errorf("encode risk policy rules: %w", err)
	}
	version, err := s.NextVersion(ctx, tenantID)
	if err != nil {
		return domain.Policy{}, err
	}
	_, err = s.queries(ctx).InsertRiskPolicy(ctx, riskstore.InsertRiskPolicyParams{
		ID:          p.ID,
		TenantID:    p.TenantID,
		Version:     int32(version),
		Status:      string(p.Status),
		Rules:       rules,
		CreatedAt:   p.CreatedAt.UTC(),
		ActivatedAt: p.ActivatedAt,
	})
	if err != nil {
		return domain.Policy{}, fmt.Errorf("ensure default risk policy: %w", err)
	}
	return s.ActivePolicy(ctx, tenantID)
}

// List returns the tenant's policy versions, optionally filtered by status.
func (s *Store) List(ctx context.Context, tenantID, status string) ([]domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := s.queries(ctx).ListRiskPolicies(ctx, riskstore.ListRiskPoliciesParams{
		TenantID: tenantID, Column2: status,
	})
	if err != nil {
		return nil, fmt.Errorf("list risk policies: %w", err)
	}
	policies := make([]domain.Policy, 0, len(rows))
	for _, row := range rows {
		policy, err := toDomainPolicy(row)
		if err != nil {
			return nil, err
		}
		policies = append(policies, policy)
	}
	return policies, nil
}

// Get returns one policy version of the tenant.
func (s *Store) Get(ctx context.Context, tenantID, policyID string) (domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Policy{}, err
	}
	row, err := s.queries(ctx).GetRiskPolicy(ctx, riskstore.GetRiskPolicyParams{
		TenantID: tenantID, ID: policyID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Policy{}, application.ErrPolicyNotFound
	}
	if err != nil {
		return domain.Policy{}, fmt.Errorf("get risk policy: %w", err)
	}
	return toDomainPolicy(row)
}

// NextVersion returns the next available policy version for the tenant.
func (s *Store) NextVersion(ctx context.Context, tenantID string) (int, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return 0, err
	}
	next, err := s.queries(ctx).GetNextRiskPolicyVersion(ctx, tenantID)
	if err != nil {
		return 0, fmt.Errorf("next risk policy version: %w", err)
	}
	return int(next), nil
}

// Insert persists a new policy version, rejecting version collisions.
func (s *Store) Insert(ctx context.Context, policy domain.Policy) error {
	if err := postgres.RequireTenant(policy.TenantID); err != nil {
		return err
	}
	rules, err := json.Marshal(policy.Rules)
	if err != nil {
		return fmt.Errorf("encode risk policy rules: %w", err)
	}
	affected, err := s.queries(ctx).InsertRiskPolicy(ctx, riskstore.InsertRiskPolicyParams{
		ID:          policy.ID,
		TenantID:    policy.TenantID,
		Version:     int32(policy.Version),
		Status:      string(policy.Status),
		Rules:       rules,
		CreatedAt:   policy.CreatedAt.UTC(),
		ActivatedAt: policy.ActivatedAt,
	})
	if err != nil {
		return fmt.Errorf("insert risk policy: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: version %d already exists", application.ErrPolicyConflict, policy.Version)
	}
	return nil
}

// ArchiveActive marks the tenant's current ACTIVE policy as ARCHIVED.
func (s *Store) ArchiveActive(ctx context.Context, tenantID string) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	if err := s.queries(ctx).ArchiveActiveRiskPolicy(ctx, tenantID); err != nil {
		return fmt.Errorf("archive active risk policy: %w", err)
	}
	return nil
}

// SetActive activates a DRAFT policy version.
func (s *Store) SetActive(ctx context.Context, tenantID, policyID string, activatedAt time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	affected, err := s.queries(ctx).ActivateRiskPolicy(ctx, riskstore.ActivateRiskPolicyParams{
		TenantID: tenantID, ID: policyID, ActivatedAt: &activatedAt,
	})
	if err != nil {
		return fmt.Errorf("activate risk policy: %w", err)
	}
	if affected == 0 {
		return application.ErrPolicyConflict
	}
	return nil
}

func toDomainPolicy(row riskstore.RiskPolicy) (domain.Policy, error) {
	rules := make([]domain.Rule, 0)
	if len(row.Rules) > 0 {
		if err := json.Unmarshal(row.Rules, &rules); err != nil {
			return domain.Policy{}, fmt.Errorf("decode risk policy rules: %w", err)
		}
	}
	return domain.Policy{
		ID:          row.ID,
		TenantID:    row.TenantID,
		Version:     int(row.Version),
		Status:      domain.PolicyStatus(row.Status),
		Rules:       rules,
		CreatedAt:   row.CreatedAt,
		ActivatedAt: row.ActivatedAt,
	}, nil
}

// Save persists one risk evaluation with its explanations and input.
func (s *Store) Save(ctx context.Context, record application.DecisionRecord) error {
	if err := postgres.RequireTenant(record.TenantID); err != nil {
		return err
	}
	explanations, err := json.Marshal(record.Explanations)
	if err != nil {
		return fmt.Errorf("encode risk explanations: %w", err)
	}
	input, err := json.Marshal(record.Input)
	if err != nil {
		return fmt.Errorf("encode risk input: %w", err)
	}
	if err := s.queries(ctx).InsertRiskDecision(ctx, riskstore.InsertRiskDecisionParams{
		ID:            record.ID,
		TenantID:      record.TenantID,
		PaymentID:     record.PaymentID,
		PolicyID:      record.PolicyID,
		PolicyVersion: int32(record.PolicyVersion),
		Decision:      string(record.Decision),
		Explanations:  explanations,
		Input:         input,
		CreatedAt:     record.CreatedAt.UTC(),
	}); err != nil {
		return fmt.Errorf("save risk decision: %w", err)
	}
	return nil
}

// LatestForPayment returns the most recent risk evaluation of a payment.
func (s *Store) LatestForPayment(ctx context.Context, tenantID, paymentID string) (application.DecisionRecord, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return application.DecisionRecord{}, err
	}
	row, err := s.queries(ctx).LatestRiskDecisionForPayment(ctx, riskstore.LatestRiskDecisionForPaymentParams{
		TenantID: tenantID, PaymentID: paymentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return application.DecisionRecord{}, application.ErrDecisionNotFound
	}
	if err != nil {
		return application.DecisionRecord{}, fmt.Errorf("get latest risk decision: %w", err)
	}
	record := application.DecisionRecord{
		ID:            row.ID,
		TenantID:      row.TenantID,
		PaymentID:     row.PaymentID,
		PolicyID:      row.PolicyID,
		PolicyVersion: int(row.PolicyVersion),
		Decision:      domain.Decision(row.Decision),
		CreatedAt:     row.CreatedAt,
	}
	if len(row.Explanations) > 0 {
		if err := json.Unmarshal(row.Explanations, &record.Explanations); err != nil {
			return application.DecisionRecord{}, fmt.Errorf("decode risk explanations: %w", err)
		}
	}
	if len(row.Input) > 0 {
		if err := json.Unmarshal(row.Input, &record.Input); err != nil {
			return application.DecisionRecord{}, fmt.Errorf("decode risk input: %w", err)
		}
	}
	return record, nil
}

// GetForPayment returns the manual review of a payment.
func (s *Store) GetForPayment(ctx context.Context, tenantID, paymentID string) (domain.Review, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Review{}, err
	}
	row, err := s.queries(ctx).GetRiskReviewForPayment(ctx, riskstore.GetRiskReviewForPaymentParams{
		TenantID: tenantID, PaymentID: paymentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Review{}, application.ErrReviewNotFound
	}
	if err != nil {
		return domain.Review{}, fmt.Errorf("get risk review: %w", err)
	}
	return domain.Review{
		TenantID:   row.TenantID,
		PaymentID:  row.PaymentID,
		Status:     domain.ReviewStatus(row.Status),
		Actor:      row.Actor,
		Reason:     row.Reason,
		CreatedAt:  row.CreatedAt,
		ResolvedAt: row.ResolvedAt,
	}, nil
}

// Create inserts an OPEN manual review. A concurrent insert keeps the existing
// review, so at most one review exists per payment.
func (s *Store) Create(ctx context.Context, review domain.Review) error {
	if err := postgres.RequireTenant(review.TenantID); err != nil {
		return err
	}
	if _, err := s.queries(ctx).InsertRiskReview(ctx, riskstore.InsertRiskReviewParams{
		TenantID:   review.TenantID,
		PaymentID:  review.PaymentID,
		Status:     string(review.Status),
		Actor:      review.Actor,
		Reason:     review.Reason,
		CreatedAt:  review.CreatedAt.UTC(),
		ResolvedAt: review.ResolvedAt,
	}); err != nil {
		return fmt.Errorf("create risk review: %w", err)
	}
	return nil
}

// Resolve transitions an OPEN review to APPROVED or REJECTED.
func (s *Store) Resolve(ctx context.Context, tenantID, paymentID string, status domain.ReviewStatus, actor, reason string, resolvedAt time.Time) (domain.Review, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Review{}, err
	}
	affected, err := s.queries(ctx).ResolveRiskReview(ctx, riskstore.ResolveRiskReviewParams{
		TenantID:   tenantID,
		PaymentID:  paymentID,
		Status:     string(status),
		Actor:      actor,
		Reason:     reason,
		ResolvedAt: &resolvedAt,
	})
	if err != nil {
		return domain.Review{}, fmt.Errorf("resolve risk review: %w", err)
	}
	if affected == 0 {
		return domain.Review{}, application.ErrReviewConflict
	}
	return s.GetForPayment(ctx, tenantID, paymentID)
}

var (
	_ application.PolicyRepository   = (*Store)(nil)
	_ application.DecisionRepository = (*Store)(nil)
	_ application.ReviewRepository   = (*Store)(nil)
)
