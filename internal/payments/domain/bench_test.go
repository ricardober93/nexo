package domain

import (
	"testing"
	"time"
)

func BenchmarkNewMoney(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := NewMoney(12345, "EUR"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPaymentAuthorizationCaptureLifecycle(b *testing.B) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	amount, err := NewMoney(12345, "EUR")
	if err != nil {
		b.Fatal(err)
	}
	base, err := NewPaymentIntent("pay_bench", "ten_bench", "mer_bench", "order-bench", amount, now)
	if err != nil {
		b.Fatal(err)
	}
	authResult := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_auth"}
	captureResult := AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_capture"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		payment := base
		if err := payment.BeginAuthorization("att_auth", now); err != nil {
			b.Fatal(err)
		}
		if err := payment.ApplyAuthorization("att_auth", authResult, now); err != nil {
			b.Fatal(err)
		}
		if err := payment.BeginCapture("att_capture", payment.Amount, now); err != nil {
			b.Fatal(err)
		}
		if err := payment.ApplyCapture("att_capture", captureResult, now); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPaymentRefundReservation(b *testing.B) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	amount, err := NewMoney(50000, "EUR")
	if err != nil {
		b.Fatal(err)
	}
	payment, err := NewPaymentIntent("pay_bench", "ten_bench", "mer_bench", "order-bench", amount, now)
	if err != nil {
		b.Fatal(err)
	}
	if err := payment.BeginAuthorization("att_auth", now); err != nil {
		b.Fatal(err)
	}
	if err := payment.ApplyAuthorization("att_auth", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_auth"}, now); err != nil {
		b.Fatal(err)
	}
	if err := payment.BeginCapture("att_capture", payment.Amount, now); err != nil {
		b.Fatal(err)
	}
	if err := payment.ApplyCapture("att_capture", AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_capture"}, now); err != nil {
		b.Fatal(err)
	}
	refundAmount, err := NewMoney(12500, "EUR")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		candidate := payment
		if err := candidate.ReserveRefund("refund_bench", refundAmount, now); err != nil {
			b.Fatal(err)
		}
		if err := candidate.SettleRefund("refund_bench", refundAmount, now); err != nil {
			b.Fatal(err)
		}
	}
}
