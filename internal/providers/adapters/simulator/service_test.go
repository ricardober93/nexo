package simulator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

type noopStore struct{}

func (noopStore) Ping(context.Context) error { return nil }
func (noopStore) GetOperation(context.Context, string, string) (OperationRecord, error) {
	return OperationRecord{}, ErrOperationNotFound
}
func (noopStore) CreateOperation(context.Context, OperationRecord) (bool, error) {
	return true, nil
}
func (noopStore) ConsumeFault(context.Context, string, Operation) (Fault, bool, error) {
	return Fault{}, false, nil
}
func (noopStore) UpsertFault(context.Context, Fault) error             { return nil }
func (noopStore) DeleteFault(context.Context, string, Operation) error { return nil }
func (noopStore) Statement(context.Context, string, time.Time, time.Time) ([]StatementLine, error) {
	return nil, nil
}

func TestCapabilitiesAndUnsupportedOperation(t *testing.T) {
	cfg := ProviderConfig{
		ID:             "limited-pay",
		Currencies:     []string{"EUR"},
		Operations:     []Operation{OperationAuthorize, OperationCapture, OperationCancel},
		MinAmountMinor: 1,
		MaxAmountMinor: 1000,
	}
	svc, err := NewService(noopStore{}, []ProviderConfig{cfg})
	if err != nil {
		t.Fatalf("NewService() unexpected error = %v", err)
	}

	caps, err := svc.Capabilities(context.Background(), "limited-pay")
	if err != nil {
		t.Fatalf("Capabilities() unexpected error = %v", err)
	}
	if caps.ProviderID != "limited-pay" {
		t.Fatalf("capabilities provider = %q", caps.ProviderID)
	}
	for _, operation := range caps.Operations {
		if operation == providers.OperationRefund {
			t.Fatalf("capabilities operations = %v, must not include REFUND", caps.Operations)
		}
	}

	_, err = svc.Execute(context.Background(), Request{
		ProviderID:     "limited-pay",
		IdempotencyKey: "refund-key",
		Operation:      OperationRefund,
		PaymentID:      "pay_1",
		RefundID:       "ref_1",
		Amount:         providers.Amount{MinorUnits: 100, Currency: "EUR"},
	})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("Refund() error = %v, want %v", err, ErrUnsupportedOperation)
	}

	if _, err := svc.SetFault(context.Background(), "limited-pay", OperationAuthorize, FaultLatency, 1, 0); !errors.Is(err, ErrInvalidFault) {
		t.Fatalf("SetFault() latency without ms error = %v, want %v", err, ErrInvalidFault)
	}
}

func TestNewServiceRejectsDuplicateProviders(t *testing.T) {
	cfg := DefaultProviderConfig("alpha-pay", 0)
	if _, err := NewService(noopStore{}, []ProviderConfig{cfg, cfg}); err == nil {
		t.Fatal("NewService() duplicate providers error = nil, want error")
	}
}
