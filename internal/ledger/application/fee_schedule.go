package application

import (
	"context"
	"fmt"
	"math"

	"github.com/ricardober93/nexo/internal/ledger/domain"
)

const (
	// DefaultCaptureFeeBPS is 300 basis points (3%) of the captured amount.
	DefaultCaptureFeeBPS int64 = 300
	// DefaultCaptureFeeFixedMinor is zero minor units.
	DefaultCaptureFeeFixedMinor int64 = 0
	maxBPS                      int64 = 10000
)

// FeeRule overrides the default capture fee for a tenant and/or provider. An
// empty TenantID or ProviderID acts as a wildcard; the most specific rule wins.
type FeeRule struct {
	TenantID   string
	ProviderID string
	BPS        int64
	FixedMinor int64
}

// FeeSchedule resolves the capture fee with integer arithmetic.
type FeeSchedule struct {
	defaultBPS        int64
	defaultFixedMinor int64
	overrides         []FeeRule
}

// NewFeeSchedule validates and builds a fee schedule. Callers configure the
// documented defaults (300 bps, 0 fixed) or an explicit override.
func NewFeeSchedule(defaultBPS, defaultFixedMinor int64, overrides []FeeRule) (FeeSchedule, error) {
	if defaultBPS < 0 || defaultBPS > maxBPS {
		return FeeSchedule{}, fmt.Errorf("%w: default fee bps must be between 0 and %d", domain.ErrInvalidArgument, maxBPS)
	}
	if defaultFixedMinor < 0 {
		return FeeSchedule{}, fmt.Errorf("%w: default fixed fee cannot be negative", domain.ErrInvalidArgument)
	}
	for i, rule := range overrides {
		if rule.BPS < 0 || rule.BPS > maxBPS {
			return FeeSchedule{}, fmt.Errorf("%w: override %d fee bps must be between 0 and %d", domain.ErrInvalidArgument, i, maxBPS)
		}
		if rule.FixedMinor < 0 {
			return FeeSchedule{}, fmt.Errorf("%w: override %d fixed fee cannot be negative", domain.ErrInvalidArgument, i)
		}
	}
	return FeeSchedule{
		defaultBPS:        defaultBPS,
		defaultFixedMinor: defaultFixedMinor,
		overrides:         append([]FeeRule(nil), overrides...),
	}, nil
}

// CaptureFee returns the platform fee for a capture. The fee is
// floor(amount * bps / 10000) + fixed_minor, always in integer minor units.
func (s FeeSchedule) CaptureFee(_ context.Context, tenantID, providerID string, amount domain.Money) (domain.Money, error) {
	if err := amount.ValidatePositive(); err != nil {
		return domain.Money{}, err
	}
	bps, fixed := s.ruleFor(tenantID, providerID)
	fee, err := calculateFee(amount.MinorUnits, bps, fixed)
	if err != nil {
		return domain.Money{}, err
	}
	return domain.Money{MinorUnits: fee, Currency: amount.Currency}, nil
}

func (s FeeSchedule) ruleFor(tenantID, providerID string) (bps, fixed int64) {
	bps, fixed = s.defaultBPS, s.defaultFixedMinor
	best := -1
	for _, rule := range s.overrides {
		if rule.TenantID != "" && rule.TenantID != tenantID {
			continue
		}
		if rule.ProviderID != "" && rule.ProviderID != providerID {
			continue
		}
		specificity := 0
		if rule.TenantID != "" {
			specificity += 2
		}
		if rule.ProviderID != "" {
			specificity++
		}
		if specificity > best {
			best = specificity
			bps, fixed = rule.BPS, rule.FixedMinor
		}
	}
	return bps, fixed
}

func calculateFee(amountMinor, bps, fixedMinor int64) (int64, error) {
	if bps > 0 && amountMinor > math.MaxInt64/bps {
		return 0, fmt.Errorf("%w: %d * %d exceeds int64", domain.ErrAmountOverflow, amountMinor, bps)
	}
	fee := amountMinor * bps / maxBPS
	if fee > math.MaxInt64-fixedMinor {
		return 0, fmt.Errorf("%w: %d + %d exceeds int64", domain.ErrAmountOverflow, fee, fixedMinor)
	}
	fee += fixedMinor
	if fee > amountMinor {
		return 0, fmt.Errorf("%w: fee %d exceeds captured amount %d", ErrFeeExceedsAmount, fee, amountMinor)
	}
	return fee, nil
}
