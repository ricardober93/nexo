// Package domain contains the deterministic risk rules, policies, reviews and
// evaluation results. It has no infrastructure dependencies.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidArgument marks invalid risk input, policies or review commands.
var ErrInvalidArgument = errors.New("invalid risk argument")

// Decision is the outcome of a risk evaluation.
type Decision string

const (
	DecisionAllow  Decision = "ALLOW"
	DecisionDeny   Decision = "DENY"
	DecisionReview Decision = "REVIEW"
)

// IsValid reports whether the decision is known.
func (d Decision) IsValid() bool {
	switch d {
	case DecisionAllow, DecisionDeny, DecisionReview:
		return true
	default:
		return false
	}
}

// PolicyStatus is the lifecycle state of a risk policy version.
type PolicyStatus string

const (
	PolicyDraft    PolicyStatus = "DRAFT"
	PolicyActive   PolicyStatus = "ACTIVE"
	PolicyArchived PolicyStatus = "ARCHIVED"
)

// IsValid reports whether the policy status is known.
func (s PolicyStatus) IsValid() bool {
	switch s {
	case PolicyDraft, PolicyActive, PolicyArchived:
		return true
	default:
		return false
	}
}

// RuleType identifies a deterministic risk rule.
type RuleType string

const (
	RuleMaxAmount         RuleType = "MAX_AMOUNT"
	RuleMaxAmountWindow   RuleType = "MAX_AMOUNT_WINDOW"
	RuleMaxCountWindow    RuleType = "MAX_COUNT_WINDOW"
	RuleBlockedMerchant   RuleType = "BLOCKED_MERCHANT"
	RuleReviewAboveAmount RuleType = "REVIEW_ABOVE_AMOUNT"
)

// IsValid reports whether the rule type is known.
func (t RuleType) IsValid() bool {
	switch t {
	case RuleMaxAmount, RuleMaxAmountWindow, RuleMaxCountWindow, RuleBlockedMerchant, RuleReviewAboveAmount:
		return true
	default:
		return false
	}
}

// Rule is one deterministic policy rule. Threshold is expressed in minor units
// for amount and count rules.
type Rule struct {
	ID            string   `json:"id"`
	Type          RuleType `json:"type"`
	Threshold     int64    `json:"threshold,omitempty"`
	WindowSeconds int      `json:"window_seconds,omitempty"`
	MerchantID    string   `json:"merchant_id,omitempty"`
}

// Policy is a versioned set of risk rules.
type Policy struct {
	ID          string       `json:"id"`
	TenantID    string       `json:"tenant_id"`
	Version     int          `json:"version"`
	Status      PolicyStatus `json:"status"`
	Rules       []Rule       `json:"rules"`
	CreatedAt   time.Time    `json:"created_at"`
	ActivatedAt *time.Time   `json:"activated_at,omitempty"`
}

// Input is the operation evaluated by the risk rules.
type Input struct {
	TenantID    string    `json:"tenant_id"`
	MerchantID  string    `json:"merchant_id"`
	PaymentID   string    `json:"payment_id"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Now         time.Time `json:"now"`
}

// WindowStats is the confirmed history inside one time window.
type WindowStats struct {
	AmountMinor int64
	Count       int
}

// History is the confirmed payment history used by frequency and accumulated
// amount rules. Windows maps a window length in seconds to its stats; the
// flat fields remain the default for single-window callers and tests.
type History struct {
	WindowAmountMinor int64
	WindowCount       int
	Windows           map[int]WindowStats
}

// ForWindow returns the stats for the given window, falling back to the flat
// fields when no per-window map was provided.
func (h History) ForWindow(windowSeconds int) WindowStats {
	if h.Windows != nil {
		if stats, ok := h.Windows[windowSeconds]; ok {
			return stats
		}
	}
	return WindowStats{AmountMinor: h.WindowAmountMinor, Count: h.WindowCount}
}

// Explanation records how one rule contributed to the decision.
type Explanation struct {
	RuleID   string   `json:"rule_id"`
	RuleType RuleType `json:"rule_type"`
	Reason   string   `json:"reason"`
}

// Result is the deterministic outcome of evaluating a policy.
type Result struct {
	Decision      Decision
	PolicyID      string
	PolicyVersion int
	Explanations  []Explanation
}

// ReviewStatus is the state of a manual risk review.
type ReviewStatus string

const (
	ReviewOpen     ReviewStatus = "OPEN"
	ReviewApproved ReviewStatus = "APPROVED"
	ReviewRejected ReviewStatus = "REJECTED"
)

// Review is a manual review of a payment held by a REVIEW decision.
type Review struct {
	TenantID   string
	PaymentID  string
	Status     ReviewStatus
	Actor      string
	Reason     string
	CreatedAt  time.Time
	ResolvedAt *time.Time
}

// ValidateRule checks that a rule is complete and coherent.
func ValidateRule(rule Rule) error {
	if strings.TrimSpace(rule.ID) == "" {
		return fmt.Errorf("%w: rule id is required", ErrInvalidArgument)
	}
	if !rule.Type.IsValid() {
		return fmt.Errorf("%w: unsupported rule type %q", ErrInvalidArgument, rule.Type)
	}
	switch rule.Type {
	case RuleMaxAmount, RuleMaxAmountWindow, RuleMaxCountWindow, RuleReviewAboveAmount:
		if rule.Threshold <= 0 {
			return fmt.Errorf("%w: rule %s threshold must be positive", ErrInvalidArgument, rule.ID)
		}
	}
	switch rule.Type {
	case RuleMaxAmountWindow, RuleMaxCountWindow:
		if rule.WindowSeconds <= 0 {
			return fmt.Errorf("%w: rule %s window_seconds must be positive", ErrInvalidArgument, rule.ID)
		}
	}
	if rule.Type == RuleBlockedMerchant && strings.TrimSpace(rule.MerchantID) == "" {
		return fmt.Errorf("%w: rule %s merchant_id is required", ErrInvalidArgument, rule.ID)
	}
	return nil
}

// Validate checks policy rules and their uniqueness.
func (p Policy) Validate() error {
	seen := make(map[string]struct{}, len(p.Rules))
	for _, rule := range p.Rules {
		if err := ValidateRule(rule); err != nil {
			return err
		}
		if _, ok := seen[rule.ID]; ok {
			return fmt.Errorf("%w: duplicate rule id %q", ErrInvalidArgument, rule.ID)
		}
		seen[rule.ID] = struct{}{}
	}
	return nil
}
