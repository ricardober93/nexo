package payments

import (
	"context"
	"errors"

	paymentsapplication "github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/risk/application"
	"github.com/ricardober93/nexo/internal/risk/domain"
)

// Adapter exposes RiskService through the payments application ports.
type Adapter struct {
	service *application.RiskService
}

// NewAdapter builds the risk payments adapter.
func NewAdapter(service *application.RiskService) *Adapter {
	return &Adapter{service: service}
}

func toAssessment(result domain.Result) paymentsapplication.RiskAssessment {
	explanations := make([]paymentsapplication.RiskExplanation, 0, len(result.Explanations))
	for _, explanation := range result.Explanations {
		explanations = append(explanations, paymentsapplication.RiskExplanation{
			RuleID:   explanation.RuleID,
			RuleType: string(explanation.RuleType),
			Reason:   explanation.Reason,
		})
	}
	return paymentsapplication.RiskAssessment{
		Decision:      string(result.Decision),
		PolicyID:      result.PolicyID,
		PolicyVersion: result.PolicyVersion,
		Explanations:  explanations,
	}
}

// EvaluateRisk evaluates and persists the risk decision for a payment.
func (a *Adapter) EvaluateRisk(ctx context.Context, cmd paymentsapplication.RiskEvaluationCommand) (paymentsapplication.RiskAssessment, error) {
	result, err := a.service.Evaluate(ctx, application.EvaluateCommand{
		TenantID:    cmd.TenantID,
		MerchantID:  cmd.MerchantID,
		PaymentID:   cmd.PaymentID,
		AmountMinor: cmd.AmountMinor,
		Currency:    cmd.Currency,
	})
	if err != nil {
		if errors.Is(err, domain.ErrInvalidArgument) {
			return paymentsapplication.RiskAssessment{}, paymentsapplication.ErrRiskValidation
		}
		return paymentsapplication.RiskAssessment{}, err
	}
	return toAssessment(result), nil
}

// LatestRisk returns the latest persisted assessment for a payment.
func (a *Adapter) LatestRisk(ctx context.Context, tenantID, paymentID string) (paymentsapplication.RiskAssessment, bool, error) {
	record, err := a.service.LatestDecision(ctx, tenantID, paymentID)
	if err != nil {
		if errors.Is(err, application.ErrDecisionNotFound) {
			return paymentsapplication.RiskAssessment{}, false, nil
		}
		if errors.Is(err, domain.ErrInvalidArgument) {
			return paymentsapplication.RiskAssessment{}, false, paymentsapplication.ErrRiskValidation
		}
		return paymentsapplication.RiskAssessment{}, false, err
	}
	explanations := make([]paymentsapplication.RiskExplanation, 0, len(record.Explanations))
	for _, explanation := range record.Explanations {
		explanations = append(explanations, paymentsapplication.RiskExplanation{
			RuleID:   explanation.RuleID,
			RuleType: string(explanation.RuleType),
			Reason:   explanation.Reason,
		})
	}
	return paymentsapplication.RiskAssessment{
		Decision:      string(record.Decision),
		PolicyID:      record.PolicyID,
		PolicyVersion: record.PolicyVersion,
		Explanations:  explanations,
	}, true, nil
}

// ReviewRisk resolves an OPEN manual review.
func (a *Adapter) ReviewRisk(ctx context.Context, cmd paymentsapplication.RiskReviewCommand) error {
	err := a.service.Review(ctx, application.ReviewCommand{
		TenantID:  cmd.TenantID,
		PaymentID: cmd.PaymentID,
		Actor:     cmd.Actor,
		Decision:  cmd.Decision,
		Reason:    cmd.Reason,
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, application.ErrReviewNotFound):
		return paymentsapplication.ErrRiskReviewNotFound
	case errors.Is(err, application.ErrReviewConflict):
		return paymentsapplication.ErrRiskReviewConflict
	case errors.Is(err, domain.ErrInvalidArgument):
		return paymentsapplication.ErrRiskValidation
	default:
		return err
	}
}

var (
	_ paymentsapplication.RiskEvaluator = (*Adapter)(nil)
	_ paymentsapplication.RiskReader    = (*Adapter)(nil)
	_ paymentsapplication.RiskReviewer  = (*Adapter)(nil)
)
