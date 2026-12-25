package domain

import (
	"errors"
	"math"
	"testing"
)

func TestNewMoney(t *testing.T) {
	tests := []struct {
		name     string
		minor    int64
		currency string
		wantErr  error
	}{
		{name: "valid EUR", minor: 100000, currency: "EUR"},
		{name: "valid zero-decimal JPY", minor: 500, currency: "JPY"},
		{name: "zero amount", minor: 0, currency: "EUR", wantErr: ErrInvalidAmount},
		{name: "negative amount", minor: -1, currency: "EUR", wantErr: ErrInvalidAmount},
		{name: "unknown currency", minor: 100, currency: "XYZ", wantErr: ErrUnsupportedCurrency},
		{name: "lowercase currency", minor: 100, currency: "eur", wantErr: ErrUnsupportedCurrency},
		{name: "empty currency", minor: 100, currency: "", wantErr: ErrUnsupportedCurrency},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewMoney(tt.minor, tt.currency)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("NewMoney() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewMoney() unexpected error = %v", err)
			}
			if got.MinorUnits != tt.minor || string(got.Currency) != tt.currency {
				t.Fatalf("NewMoney() = %+v, want %d %s", got, tt.minor, tt.currency)
			}
		})
	}
}

func TestCurrencyExponent(t *testing.T) {
	tests := []struct {
		currency string
		want     int
		wantErr  error
	}{
		{currency: "EUR", want: 2},
		{currency: "USD", want: 2},
		{currency: "JPY", want: 0},
		{currency: "CLP", want: 0},
		{currency: "XYZ", wantErr: ErrUnsupportedCurrency},
	}
	for _, tt := range tests {
		t.Run(tt.currency, func(t *testing.T) {
			got, err := Currency(tt.currency).Exponent()
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Exponent() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("Exponent() = %d, %v, want %d", got, err, tt.want)
			}
		})
	}
}

func TestZeroMoney(t *testing.T) {
	got, err := ZeroMoney("EUR")
	if err != nil {
		t.Fatalf("ZeroMoney() unexpected error = %v", err)
	}
	if got.MinorUnits != 0 || got.Currency != "EUR" || !got.IsZero() {
		t.Fatalf("ZeroMoney() = %+v", got)
	}
	if _, err := ZeroMoney("XYZ"); !errors.Is(err, ErrUnsupportedCurrency) {
		t.Fatalf("ZeroMoney() error = %v, want %v", err, ErrUnsupportedCurrency)
	}
}

func TestMoneyAdd(t *testing.T) {
	eur100, _ := NewMoney(100, "EUR")
	eur50, _ := NewMoney(50, "EUR")
	usd100, _ := NewMoney(100, "USD")

	got, err := eur100.Add(eur50)
	if err != nil || got.MinorUnits != 150 || got.Currency != "EUR" {
		t.Fatalf("Add() = %+v, %v, want 150 EUR", got, err)
	}
	if _, err := eur100.Add(usd100); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("Add() mixed currencies error = %v, want %v", err, ErrCurrencyMismatch)
	}
	almostMax := Money{MinorUnits: math.MaxInt64, Currency: "EUR"}
	one := Money{MinorUnits: 1, Currency: "EUR"}
	if _, err := almostMax.Add(one); !errors.Is(err, ErrAmountOverflow) {
		t.Fatalf("Add() overflow error = %v, want %v", err, ErrAmountOverflow)
	}
	negative := Money{MinorUnits: -1, Currency: "EUR"}
	if _, err := eur100.Add(negative); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("Add() negative operand error = %v, want %v", err, ErrInvalidAmount)
	}
}

func TestMoneySub(t *testing.T) {
	eur100, _ := NewMoney(100, "EUR")
	eur40, _ := NewMoney(40, "EUR")
	eur200, _ := NewMoney(200, "EUR")
	usd100, _ := NewMoney(100, "USD")

	got, err := eur100.Sub(eur40)
	if err != nil || got.MinorUnits != 60 {
		t.Fatalf("Sub() = %+v, %v, want 60 EUR", got, err)
	}
	if _, err := eur100.Sub(eur200); !errors.Is(err, ErrInsufficientAmount) {
		t.Fatalf("Sub() insufficient error = %v, want %v", err, ErrInsufficientAmount)
	}
	if _, err := eur100.Sub(usd100); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("Sub() mixed currencies error = %v, want %v", err, ErrCurrencyMismatch)
	}
}
