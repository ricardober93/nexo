package domain

import (
	"fmt"
	"strings"
)

// Evaluate applies every rule in policy order and returns the highest
// precedence outcome: DENY over REVIEW over ALLOW. It is a pure function, so
// the same input, policy and history always produce the same result and
// explanations.
func Evaluate(input Input, policy Policy, history History) (Result, error) {
	if input.AmountMinor <= 0 {
		return Result{}, fmt.Errorf("%w: amount_minor must be positive", ErrInvalidArgument)
	}
	if strings.TrimSpace(input.Currency) == "" {
		return Result{}, fmt.Errorf("%w: currency is required", ErrInvalidArgument)
	}
	if policy.TenantID != "" && input.TenantID != "" && policy.TenantID != input.TenantID {
		return Result{}, fmt.Errorf("%w: policy tenant does not match input tenant", ErrInvalidArgument)
	}
	if err := policy.Validate(); err != nil {
		return Result{}, err
	}

	result := Result{
		Decision:      DecisionAllow,
		PolicyID:      policy.ID,
		PolicyVersion: policy.Version,
	}
	for _, rule := range policy.Rules {
		explanation, triggered, outcome := evaluateRule(input, rule, history)
		result.Explanations = append(result.Explanations, explanation)
		if triggered && decisionRank(outcome) > decisionRank(result.Decision) {
			result.Decision = outcome
		}
	}
	if len(result.Explanations) == 0 {
		result.Explanations = []Explanation{{
			RuleID: "policy",
			Reason: "allowed: no risk rules configured",
		}}
	}
	return result, nil
}

func evaluateRule(input Input, rule Rule, history History) (Explanation, bool, Decision) {
	explanation := Explanation{RuleID: rule.ID, RuleType: rule.Type}
	switch rule.Type {
	case RuleMaxAmount:
		if input.AmountMinor > rule.Threshold {
			explanation.Reason = fmt.Sprintf("amount %d exceeds max amount %d", input.AmountMinor, rule.Threshold)
			return explanation, true, DecisionDeny
		}
		explanation.Reason = fmt.Sprintf("amount %d within max amount %d", input.AmountMinor, rule.Threshold)
	case RuleMaxAmountWindow:
		stats := history.ForWindow(rule.WindowSeconds)
		accumulated := stats.AmountMinor + input.AmountMinor
		if accumulated > rule.Threshold {
			explanation.Reason = fmt.Sprintf(
				"accumulated amount %d (%d in window + %d) exceeds max amount %d for %d seconds",
				accumulated, stats.AmountMinor, input.AmountMinor, rule.Threshold, rule.WindowSeconds,
			)
			return explanation, true, DecisionDeny
		}
		explanation.Reason = fmt.Sprintf(
			"accumulated amount %d within max amount %d for %d seconds",
			accumulated, rule.Threshold, rule.WindowSeconds,
		)
	case RuleMaxCountWindow:
		stats := history.ForWindow(rule.WindowSeconds)
		total := stats.Count + 1
		if int64(total) > rule.Threshold {
			explanation.Reason = fmt.Sprintf(
				"payment count %d (%d in window + current payment) exceeds max count %d for %d seconds",
				total, stats.Count, rule.Threshold, rule.WindowSeconds,
			)
			return explanation, true, DecisionDeny
		}
		explanation.Reason = fmt.Sprintf(
			"payment count %d within max count %d for %d seconds",
			total, rule.Threshold, rule.WindowSeconds,
		)
	case RuleBlockedMerchant:
		if rule.MerchantID == input.MerchantID {
			explanation.Reason = fmt.Sprintf("merchant %s is blocked", input.MerchantID)
			return explanation, true, DecisionDeny
		}
		explanation.Reason = fmt.Sprintf("merchant %s is not blocked", input.MerchantID)
	case RuleReviewAboveAmount:
		if input.AmountMinor > rule.Threshold {
			explanation.Reason = fmt.Sprintf("amount %d requires review above %d", input.AmountMinor, rule.Threshold)
			return explanation, true, DecisionReview
		}
		explanation.Reason = fmt.Sprintf("amount %d at or below review threshold %d", input.AmountMinor, rule.Threshold)
	}
	return explanation, false, DecisionAllow
}

func decisionRank(decision Decision) int {
	switch decision {
	case DecisionDeny:
		return 2
	case DecisionReview:
		return 1
	default:
		return 0
	}
}
