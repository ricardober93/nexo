package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/risk/domain"
)

const maxReviewReasonLength = 500

// Dependencies groups the collaborators of RiskService.
type Dependencies struct {
	Policies   PolicyRepository
	Decisions  DecisionRepository
	Reviews    ReviewRepository
	History    HistorySource
	Audit      AuditRecorder
	UnitOfWork UnitOfWork
	Clock      Clock
	IDs        IDGenerator
}

// RiskService implements deterministic risk evaluation and manual reviews.
type RiskService struct {
	policies  PolicyRepository
	decisions DecisionRepository
	reviews   ReviewRepository
	history   HistorySource
	audit     AuditRecorder
	uow       UnitOfWork
	clock     Clock
	ids       IDGenerator
}

// NewRiskService validates dependencies and builds the service.
func NewRiskService(deps Dependencies) (*RiskService, error) {
	if deps.Policies == nil || deps.Decisions == nil || deps.Reviews == nil ||
		deps.History == nil || deps.Audit == nil || deps.UnitOfWork == nil ||
		deps.Clock == nil || deps.IDs == nil {
		return nil, errors.New("risk service: missing dependency")
	}
	return &RiskService{
		policies:  deps.Policies,
		decisions: deps.Decisions,
		reviews:   deps.Reviews,
		history:   deps.History,
		audit:     deps.Audit,
		uow:       deps.UnitOfWork,
		clock:     deps.Clock,
		ids:       deps.IDs,
	}, nil
}

// EvaluateCommand requests a deterministic evaluation for one payment.
type EvaluateCommand struct {
	TenantID    string
	MerchantID  string
	PaymentID   string
	AmountMinor int64
	Currency    string
}

// Evaluate evaluates and persists the risk decision (and an OPEN review when
// the outcome is REVIEW) for a payment. When a review already exists it
// controls the outcome: APPROVED continues as ALLOW, REJECTED stops as DENY
// and OPEN remains REVIEW.
func (s *RiskService) Evaluate(ctx context.Context, cmd EvaluateCommand) (domain.Result, error) {
	if strings.TrimSpace(cmd.TenantID) == "" || strings.TrimSpace(cmd.MerchantID) == "" ||
		strings.TrimSpace(cmd.PaymentID) == "" || strings.TrimSpace(cmd.Currency) == "" {
		return domain.Result{}, fmt.Errorf("%w: tenant, merchant, payment and currency are required", domain.ErrInvalidArgument)
	}
	if cmd.AmountMinor <= 0 {
		return domain.Result{}, fmt.Errorf("%w: amount must be positive", domain.ErrInvalidArgument)
	}

	var result domain.Result
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		policy, err := s.ensureActivePolicy(ctx, cmd.TenantID)
		if err != nil {
			return err
		}
		now := s.clock.Now().UTC()
		input := domain.Input{
			TenantID:    cmd.TenantID,
			MerchantID:  cmd.MerchantID,
			PaymentID:   cmd.PaymentID,
			AmountMinor: cmd.AmountMinor,
			Currency:    cmd.Currency,
			Now:         now,
		}

		review, err := s.reviews.GetForPayment(ctx, cmd.TenantID, cmd.PaymentID)
		switch {
		case err == nil:
			result = resultForReview(policy, review)
		case errors.Is(err, ErrReviewNotFound):
			history, historyErr := s.historyForPolicy(ctx, policy, cmd, now)
			if historyErr != nil {
				return historyErr
			}
			result, err = domain.Evaluate(input, policy, history)
			if err != nil {
				return err
			}
			if result.Decision == domain.DecisionReview {
				if createErr := s.reviews.Create(ctx, domain.Review{
					TenantID:  cmd.TenantID,
					PaymentID: cmd.PaymentID,
					Status:    domain.ReviewOpen,
					CreatedAt: now,
				}); createErr != nil {
					return createErr
				}
			}
		default:
			return err
		}

		if err := s.decisions.Save(ctx, DecisionRecord{
			ID:            s.ids.NewID("rdec"),
			TenantID:      cmd.TenantID,
			PaymentID:     cmd.PaymentID,
			PolicyID:      policy.ID,
			PolicyVersion: policy.Version,
			Decision:      result.Decision,
			Explanations:  append([]domain.Explanation(nil), result.Explanations...),
			Input:         input,
			CreatedAt:     now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return domain.Result{}, err
	}
	return result, nil
}

func (s *RiskService) ensureActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	policy, err := s.policies.ActivePolicy(ctx, tenantID)
	if errors.Is(err, ErrPolicyNotFound) {
		now := s.clock.Now().UTC()
		defaultPolicy := domain.Policy{
			ID:          s.ids.NewID("riskpol"),
			TenantID:    tenantID,
			Version:     1,
			Status:      domain.PolicyActive,
			Rules:       []domain.Rule{},
			CreatedAt:   now,
			ActivatedAt: &now,
		}
		return s.policies.EnsureDefaultPolicy(ctx, tenantID, defaultPolicy)
	}
	return policy, err
}

func (s *RiskService) historyForPolicy(ctx context.Context, policy domain.Policy, cmd EvaluateCommand, now time.Time) (domain.History, error) {
	windows := make([]int, 0)
	seen := map[int]struct{}{}
	for _, rule := range policy.Rules {
		if rule.Type != domain.RuleMaxAmountWindow && rule.Type != domain.RuleMaxCountWindow {
			continue
		}
		if _, ok := seen[rule.WindowSeconds]; ok {
			continue
		}
		seen[rule.WindowSeconds] = struct{}{}
		windows = append(windows, rule.WindowSeconds)
	}
	if len(windows) == 0 {
		return domain.History{}, nil
	}
	sort.Ints(windows)
	return s.history.History(ctx, HistoryQuery{
		TenantID:   cmd.TenantID,
		MerchantID: cmd.MerchantID,
		Currency:   cmd.Currency,
		At:         now,
		Windows:    windows,
	})
}

func resultForReview(policy domain.Policy, review domain.Review) domain.Result {
	result := domain.Result{
		Decision:      domain.DecisionAllow,
		PolicyID:      policy.ID,
		PolicyVersion: policy.Version,
	}
	switch review.Status {
	case domain.ReviewApproved:
		result.Explanations = []domain.Explanation{{
			RuleID:   "review",
			RuleType: "",
			Reason:   fmt.Sprintf("manual review approved by %s: %s", review.Actor, review.Reason),
		}}
	case domain.ReviewRejected:
		result.Decision = domain.DecisionDeny
		result.Explanations = []domain.Explanation{{
			RuleID:   "review",
			RuleType: "",
			Reason:   fmt.Sprintf("manual review rejected by %s: %s", review.Actor, review.Reason),
		}}
	default:
		result.Decision = domain.DecisionReview
		result.Explanations = []domain.Explanation{{
			RuleID:   "review",
			RuleType: "",
			Reason:   "manual review pending",
		}}
	}
	return result
}

// CreateRiskPolicyCommand requests a new DRAFT risk policy version.
type CreateRiskPolicyCommand struct {
	TenantID string
	Rules    []domain.Rule
	CopyFrom string
}

// CreateDraft creates a new DRAFT policy version for the tenant. When
// CopyFrom is set its rules are copied from an existing version.
func (s *RiskService) CreateDraft(ctx context.Context, cmd CreateRiskPolicyCommand) (domain.Policy, error) {
	if strings.TrimSpace(cmd.TenantID) == "" {
		return domain.Policy{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	copyFrom := strings.TrimSpace(cmd.CopyFrom)
	if copyFrom != "" && len(cmd.Rules) > 0 {
		return domain.Policy{}, fmt.Errorf("%w: provide rules or copy_from, not both", domain.ErrInvalidArgument)
	}

	var created domain.Policy
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		rules := append([]domain.Rule(nil), cmd.Rules...)
		if copyFrom != "" {
			source, err := s.policies.Get(ctx, cmd.TenantID, copyFrom)
			if err != nil {
				return err
			}
			rules = append([]domain.Rule(nil), source.Rules...)
		}
		version, err := s.policies.NextVersion(ctx, cmd.TenantID)
		if err != nil {
			return err
		}
		now := s.clock.Now().UTC()
		policy := domain.Policy{
			ID:        s.ids.NewID("riskpol"),
			TenantID:  cmd.TenantID,
			Version:   version,
			Status:    domain.PolicyDraft,
			Rules:     rules,
			CreatedAt: now,
		}
		if policy.Rules == nil {
			policy.Rules = []domain.Rule{}
		}
		if err := policy.Validate(); err != nil {
			return err
		}
		if err := s.policies.Insert(ctx, policy); err != nil {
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

// Activate archives the current ACTIVE policy and activates a DRAFT version.
func (s *RiskService) Activate(ctx context.Context, tenantID, policyID, actor string) (domain.Policy, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(policyID) == "" {
		return domain.Policy{}, fmt.Errorf("%w: tenant and policy are required", domain.ErrInvalidArgument)
	}
	var activated domain.Policy
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		policy, err := s.policies.Get(ctx, tenantID, policyID)
		if err != nil {
			return err
		}
		if policy.Status != domain.PolicyDraft {
			return fmt.Errorf("%w: only DRAFT policies can be activated (current status %s)", ErrPolicyConflict, policy.Status)
		}
		if err := s.policies.ArchiveActive(ctx, tenantID); err != nil {
			return err
		}
		now := s.clock.Now().UTC()
		if err := s.policies.SetActive(ctx, tenantID, policyID, now); err != nil {
			return err
		}
		activated, err = s.policies.Get(ctx, tenantID, policyID)
		if err != nil {
			return err
		}
		metadata, err := json.Marshal(map[string]any{
			"policy_id": policyID,
			"version":   activated.Version,
		})
		if err != nil {
			return fmt.Errorf("encode risk policy audit metadata: %w", err)
		}
		if actor == "" {
			actor = "system"
		}
		return s.audit.Record(ctx, tenantID, actor, "risk.policy.activated", "risk_policy", policyID, string(metadata))
	})
	if err != nil {
		return domain.Policy{}, err
	}
	return activated, nil
}

// Policies returns the tenant's risk policy versions, optionally filtered by
// status.
func (s *RiskService) Policies(ctx context.Context, tenantID, status string) ([]domain.Policy, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != "" {
		switch domain.PolicyStatus(status) {
		case domain.PolicyDraft, domain.PolicyActive, domain.PolicyArchived:
		default:
			return nil, fmt.Errorf("%w: unsupported policy status %q", domain.ErrInvalidArgument, status)
		}
	}
	var policies []domain.Policy
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var listErr error
		policies, listErr = s.policies.List(ctx, tenantID, status)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	if policies == nil {
		policies = []domain.Policy{}
	}
	return policies, nil
}

// ActivePolicy returns the tenant's ACTIVE policy, creating a default empty
// policy if none exists yet.
func (s *RiskService) ActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	if strings.TrimSpace(tenantID) == "" {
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

// LatestDecision returns the most recent persisted evaluation of a payment.
func (s *RiskService) LatestDecision(ctx context.Context, tenantID, paymentID string) (DecisionRecord, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(paymentID) == "" {
		return DecisionRecord{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	var record DecisionRecord
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		record, getErr = s.decisions.LatestForPayment(ctx, tenantID, paymentID)
		return getErr
	})
	if err != nil {
		return DecisionRecord{}, err
	}
	return record, nil
}

// ReviewCommand resolves an OPEN manual review.
type ReviewCommand struct {
	TenantID  string
	PaymentID string
	Actor     string
	Decision  string
	Reason    string
}

// Review approves or rejects a held payment review and records an immutable
// audit entry in the same transaction.
func (s *RiskService) Review(ctx context.Context, cmd ReviewCommand) error {
	actor := strings.TrimSpace(cmd.Actor)
	reason := strings.TrimSpace(cmd.Reason)
	if strings.TrimSpace(cmd.TenantID) == "" || strings.TrimSpace(cmd.PaymentID) == "" || actor == "" {
		return fmt.Errorf("%w: tenant, payment and actor are required", domain.ErrInvalidArgument)
	}
	if reason == "" {
		return fmt.Errorf("%w: reason is required", domain.ErrInvalidArgument)
	}
	if len(reason) > maxReviewReasonLength {
		return fmt.Errorf("%w: reason exceeds %d characters", domain.ErrInvalidArgument, maxReviewReasonLength)
	}
	decision := strings.ToUpper(strings.TrimSpace(cmd.Decision))
	var (
		status domain.ReviewStatus
		action string
	)
	switch decision {
	case "APPROVE":
		status = domain.ReviewApproved
		action = "risk.review.approved"
	case "REJECT":
		status = domain.ReviewRejected
		action = "risk.review.rejected"
	default:
		return fmt.Errorf("%w: decision must be APPROVE or REJECT", domain.ErrInvalidArgument)
	}

	metadata, err := json.Marshal(map[string]string{
		"decision": decision,
		"reason":   reason,
	})
	if err != nil {
		return fmt.Errorf("encode risk review audit metadata: %w", err)
	}

	return s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		review, err := s.reviews.GetForPayment(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		if review.Status != domain.ReviewOpen {
			return fmt.Errorf("%w: review is already %s", ErrReviewConflict, review.Status)
		}
		now := s.clock.Now().UTC()
		if _, err := s.reviews.Resolve(ctx, cmd.TenantID, cmd.PaymentID, status, actor, reason, now); err != nil {
			return err
		}
		if err := s.audit.Record(ctx, cmd.TenantID, actor, action, "payment", cmd.PaymentID, string(metadata)); err != nil {
			return fmt.Errorf("record risk review audit: %w", err)
		}
		return nil
	})
}
