package domain

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func baseInput() Input {
	return Input{
		TenantID:    "ten_1",
		MerchantID:  "mer_1",
		PaymentID:   "pay_1",
		AmountMinor: 60000,
		Currency:    "EUR",
		Now:         time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
	}
}

func basePolicy(rules ...Rule) Policy {
	now := baseInput().Now
	return Policy{
		ID:          "riskpol_1",
		TenantID:    "ten_1",
		Version:     1,
		Status:      PolicyActive,
		Rules:       rules,
		CreatedAt:   now,
		ActivatedAt: &now,
	}
}

func TestEvaluateDeterministicAndExplanations(t *testing.T) {
	policy := basePolicy(
		Rule{ID: "max-tx", Type: RuleMaxAmount, Threshold: 100000},
		Rule{ID: "review-high", Type: RuleReviewAboveAmount, Threshold: 50000},
		Rule{ID: "blocked", Type: RuleBlockedMerchant, MerchantID: "mer_bad"},
	)
	input := baseInput()

	first, err := Evaluate(input, policy, History{})
	if err != nil {
		t.Fatalf("Evaluate() unexpected error = %v", err)
	}
	second, err := Evaluate(input, policy, History{})
	if err != nil {
		t.Fatalf("Evaluate() second call error = %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Evaluate() is not deterministic: first=%+v second=%+v", first, second)
	}
	if first.Decision != DecisionReview {
		t.Fatalf("decision = %s, want REVIEW", first.Decision)
	}
	if first.PolicyID != policy.ID || first.PolicyVersion != policy.Version {
		t.Fatalf("policy version = %s/%d, want %s/%d", first.PolicyID, first.PolicyVersion, policy.ID, policy.Version)
	}
	if len(first.Explanations) != 3 {
		t.Fatalf("explanations = %+v, want one per evaluated rule", first.Explanations)
	}
	if first.Explanations[0].RuleID != "max-tx" || first.Explanations[1].RuleID != "review-high" ||
		first.Explanations[1].RuleType != RuleReviewAboveAmount || first.Explanations[1].Reason == "" {
		t.Fatalf("explanations = %+v", first.Explanations)
	}
}

func TestEvaluateRuleTable(t *testing.T) {
	tests := []struct {
		name     string
		rule     Rule
		input    Input
		history  History
		decision Decision
		reasonID string
	}{
		{
			name:     "max amount allows at boundary",
			rule:     Rule{ID: "max-tx", Type: RuleMaxAmount, Threshold: 50000},
			input:    func() Input { in := baseInput(); in.AmountMinor = 50000; return in }(),
			decision: DecisionAllow,
			reasonID: "max-tx",
		},
		{
			name:     "max amount denies above threshold",
			rule:     Rule{ID: "max-tx", Type: RuleMaxAmount, Threshold: 50000},
			input:    baseInput(),
			decision: DecisionDeny,
			reasonID: "max-tx",
		},
		{
			name:     "max amount window denies accumulated amount",
			rule:     Rule{ID: "window-amount", Type: RuleMaxAmountWindow, Threshold: 100000, WindowSeconds: 3600},
			input:    baseInput(),
			history:  History{Windows: map[int]WindowStats{3600: {AmountMinor: 50000, Count: 1}}},
			decision: DecisionDeny,
			reasonID: "window-amount",
		},
		{
			name:     "max amount window allows within limit",
			rule:     Rule{ID: "window-amount", Type: RuleMaxAmountWindow, Threshold: 150000, WindowSeconds: 3600},
			input:    baseInput(),
			history:  History{Windows: map[int]WindowStats{3600: {AmountMinor: 50000, Count: 1}}},
			decision: DecisionAllow,
			reasonID: "window-amount",
		},
		{
			name:     "frequency denies fourth payment in hour",
			rule:     Rule{ID: "max-count", Type: RuleMaxCountWindow, Threshold: 3, WindowSeconds: 3600},
			input:    baseInput(),
			history:  History{Windows: map[int]WindowStats{3600: {AmountMinor: 1000, Count: 3}}},
			decision: DecisionDeny,
			reasonID: "max-count",
		},
		{
			name:     "frequency allows third payment in hour",
			rule:     Rule{ID: "max-count", Type: RuleMaxCountWindow, Threshold: 3, WindowSeconds: 3600},
			input:    baseInput(),
			history:  History{Windows: map[int]WindowStats{3600: {AmountMinor: 1000, Count: 2}}},
			decision: DecisionAllow,
			reasonID: "max-count",
		},
		{
			name:     "flat history fallback supports frequency",
			rule:     Rule{ID: "max-count-flat", Type: RuleMaxCountWindow, Threshold: 2, WindowSeconds: 60},
			input:    baseInput(),
			history:  History{WindowCount: 2},
			decision: DecisionDeny,
			reasonID: "max-count-flat",
		},
		{
			name:     "blocked merchant denies",
			rule:     Rule{ID: "blocked", Type: RuleBlockedMerchant, MerchantID: "mer_1"},
			input:    baseInput(),
			decision: DecisionDeny,
			reasonID: "blocked",
		},
		{
			name:     "other merchant is not blocked",
			rule:     Rule{ID: "blocked", Type: RuleBlockedMerchant, MerchantID: "mer_2"},
			input:    baseInput(),
			decision: DecisionAllow,
			reasonID: "blocked",
		},
		{
			name:     "review above amount triggers review",
			rule:     Rule{ID: "review", Type: RuleReviewAboveAmount, Threshold: 40000},
			input:    baseInput(),
			decision: DecisionReview,
			reasonID: "review",
		},
		{
			name:     "review threshold allows at boundary",
			rule:     Rule{ID: "review", Type: RuleReviewAboveAmount, Threshold: 60000},
			input:    baseInput(),
			decision: DecisionAllow,
			reasonID: "review",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := Evaluate(tt.input, basePolicy(tt.rule), tt.history)
			if err != nil {
				t.Fatalf("Evaluate() unexpected error = %v", err)
			}
			if result.Decision != tt.decision {
				t.Fatalf("decision = %s, want %s; explanations=%+v", result.Decision, tt.decision, result.Explanations)
			}
			if len(result.Explanations) != 1 || result.Explanations[0].RuleID != tt.reasonID || result.Explanations[0].Reason == "" {
				t.Fatalf("explanations = %+v", result.Explanations)
			}
		})
	}
}

func TestEvaluatePrecedenceDenyOverReview(t *testing.T) {
	policy := basePolicy(
		Rule{ID: "review", Type: RuleReviewAboveAmount, Threshold: 10000},
		Rule{ID: "deny", Type: RuleMaxAmount, Threshold: 50000},
	)
	result, err := Evaluate(baseInput(), policy, History{})
	if err != nil {
		t.Fatalf("Evaluate() unexpected error = %v", err)
	}
	if result.Decision != DecisionDeny {
		t.Fatalf("decision = %s, want DENY", result.Decision)
	}
	if len(result.Explanations) != 2 {
		t.Fatalf("explanations = %+v, want both evaluated rules", result.Explanations)
	}
}

func TestEvaluateNoRulesAllows(t *testing.T) {
	result, err := Evaluate(baseInput(), basePolicy(), History{})
	if err != nil {
		t.Fatalf("Evaluate() unexpected error = %v", err)
	}
	if result.Decision != DecisionAllow {
		t.Fatalf("decision = %s, want ALLOW", result.Decision)
	}
	if len(result.Explanations) != 1 || result.Explanations[0].RuleID != "policy" {
		t.Fatalf("explanations = %+v", result.Explanations)
	}
}

func TestEvaluateValidation(t *testing.T) {
	valid := basePolicy(Rule{ID: "max", Type: RuleMaxAmount, Threshold: 1000})
	tests := []struct {
		name   string
		input  Input
		policy Policy
	}{
		{name: "non positive amount", input: func() Input { in := baseInput(); in.AmountMinor = 0; return in }(), policy: valid},
		{name: "missing currency", input: func() Input { in := baseInput(); in.Currency = ""; return in }(), policy: valid},
		{name: "tenant mismatch", input: func() Input { in := baseInput(); in.TenantID = "ten_other"; return in }(), policy: valid},
		{name: "invalid rule type", input: baseInput(), policy: basePolicy(Rule{ID: "bad", Type: "NOPE"})},
		{name: "missing threshold", input: baseInput(), policy: basePolicy(Rule{ID: "bad", Type: RuleMaxAmount})},
		{name: "missing window", input: baseInput(), policy: basePolicy(Rule{ID: "bad", Type: RuleMaxCountWindow, Threshold: 2})},
		{name: "missing blocked merchant", input: baseInput(), policy: basePolicy(Rule{ID: "bad", Type: RuleBlockedMerchant})},
		{name: "duplicate rule ids", input: baseInput(), policy: basePolicy(
			Rule{ID: "dup", Type: RuleMaxAmount, Threshold: 10},
			Rule{ID: "dup", Type: RuleReviewAboveAmount, Threshold: 5},
		)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Evaluate(tt.input, tt.policy, History{}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
		})
	}
}
