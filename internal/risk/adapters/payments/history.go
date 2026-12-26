// Package payments adapts the payments application contract to risk.
package payments

import (
	"context"
	"time"

	"github.com/ricardober93/nexo/internal/risk/application"
	"github.com/ricardober93/nexo/internal/risk/domain"
)

// ConfirmedStatsProvider exposes the confirmed payment aggregate contract.
type ConfirmedStatsProvider interface {
	ConfirmedStats(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (count int64, amountMinor int64, err error)
}

// ConfirmedStatsFunc adapts a function to ConfirmedStatsProvider.
type ConfirmedStatsFunc func(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (count int64, amountMinor int64, err error)

// ConfirmedStats calls the wrapped function.
func (f ConfirmedStatsFunc) ConfirmedStats(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (int64, int64, error) {
	return f(ctx, tenantID, merchantID, currency, from, to)
}

// HistorySource computes risk history windows from confirmed payments.
type HistorySource struct {
	payments ConfirmedStatsProvider
}

// NewHistorySource builds the risk history source.
func NewHistorySource(payments ConfirmedStatsProvider) *HistorySource {
	return &HistorySource{payments: payments}
}

// History returns count and accumulated amount per requested window ending at
// the evaluation instant.
func (s *HistorySource) History(ctx context.Context, query application.HistoryQuery) (domain.History, error) {
	windows := make(map[int]domain.WindowStats, len(query.Windows))
	for _, seconds := range query.Windows {
		from := query.At.Add(-time.Duration(seconds) * time.Second)
		count, amount, err := s.payments.ConfirmedStats(ctx, query.TenantID, query.MerchantID, query.Currency, from, query.At)
		if err != nil {
			return domain.History{}, err
		}
		windows[seconds] = domain.WindowStats{AmountMinor: amount, Count: int(count)}
	}
	return domain.History{Windows: windows}, nil
}

var _ application.HistorySource = (*HistorySource)(nil)
