package application

import (
	"context"
	"errors"
	"testing"

	"github.com/ricardober93/nexo/internal/ledger/domain"
)

func feeSchedule(t *testing.T, bps, fixed int64, overrides ...FeeRule) FeeSchedule {
	t.Helper()
	schedule, err := NewFeeSchedule(bps, fixed, overrides)
	if err != nil {
		t.Fatalf("NewFeeSchedule() unexpected error = %v", err)
	}
	return schedule
}

func TestFeeScheduleDefaultThreePercent(t *testing.T) {
	schedule := feeSchedule(t, DefaultCaptureFeeBPS, DefaultCaptureFeeFixedMinor)
	amount := money(t, 100000, "EUR")
	fee, err := schedule.CaptureFee(context.Background(), "ten_1", "alpha-pay", amount)
	if err != nil {
		t.Fatalf("CaptureFee() unexpected error = %v", err)
	}
	if fee.MinorUnits != 3000 || fee.Currency != "EUR" {
		t.Fatalf("fee = %+v, want 3000 EUR", fee)
	}

	// Integer arithmetic floors fractional minor units; never float.
	odd := money(t, 33333, "EUR")
	fee, err = schedule.CaptureFee(context.Background(), "ten_1", "alpha-pay", odd)
	if err != nil {
		t.Fatalf("CaptureFee() odd unexpected error = %v", err)
	}
	if fee.MinorUnits != 999 {
		t.Fatalf("fee on 33333 = %d, want 999", fee.MinorUnits)
	}
}

func TestFeeScheduleTenantAndProviderOverrides(t *testing.T) {
	schedule := feeSchedule(t, 300, 0,
		FeeRule{TenantID: "ten_1", BPS: 250},
		FeeRule{TenantID: "ten_1", ProviderID: "alpha-pay", BPS: 200, FixedMinor: 10},
		FeeRule{ProviderID: "beta-pay", BPS: 100},
	)
	amount := money(t, 100000, "EUR")

	cases := []struct {
		name     string
		tenantID string
		provider string
		want     int64
	}{
		{"tenant and provider exact", "ten_1", "alpha-pay", 2010},
		{"tenant wildcard provider", "ten_1", "beta-pay", 2500},
		{"provider wildcard tenant", "ten_2", "beta-pay", 1000},
		{"default", "ten_2", "gamma-pay", 3000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fee, err := schedule.CaptureFee(context.Background(), tc.tenantID, tc.provider, amount)
			if err != nil {
				t.Fatalf("CaptureFee() unexpected error = %v", err)
			}
			if fee.MinorUnits != tc.want {
				t.Fatalf("fee = %d, want %d", fee.MinorUnits, tc.want)
			}
		})
	}
}

func TestFeeScheduleRejectsFeeAboveAmount(t *testing.T) {
	schedule := feeSchedule(t, 300, 100000)
	amount := money(t, 100000, "EUR")
	if _, err := schedule.CaptureFee(context.Background(), "ten_1", "alpha-pay", amount); !errors.Is(err, ErrFeeExceedsAmount) {
		t.Fatalf("error = %v, want %v", err, ErrFeeExceedsAmount)
	}
}

func TestFeeScheduleValidatesConfiguration(t *testing.T) {
	if _, err := NewFeeSchedule(10001, 0, nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("bps error = %v, want %v", err, domain.ErrInvalidArgument)
	}
	if _, err := NewFeeSchedule(300, -1, nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("fixed error = %v, want %v", err, domain.ErrInvalidArgument)
	}
	if _, err := NewFeeSchedule(300, 0, []FeeRule{{BPS: -1}}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("override error = %v, want %v", err, domain.ErrInvalidArgument)
	}
}
