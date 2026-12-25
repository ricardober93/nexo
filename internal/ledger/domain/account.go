package domain

import (
	"fmt"
	"strings"
	"time"
)

// AccountType classifies a ledger account in the chart of accounts.
type AccountType string

const (
	AccountProviderClearing   AccountType = "PROVIDER_CLEARING"
	AccountMerchantPayable    AccountType = "MERCHANT_PAYABLE"
	AccountPlatformFeeRevenue AccountType = "PLATFORM_FEE_REVENUE"
)

// IsValid reports whether the account type is known.
func (t AccountType) IsValid() bool {
	switch t {
	case AccountProviderClearing, AccountMerchantPayable, AccountPlatformFeeRevenue:
		return true
	default:
		return false
	}
}

// IsDebitNormal reports whether the account increases with debits.
func (t AccountType) IsDebitNormal() bool {
	return t == AccountProviderClearing
}

// Account is an account of the chart of accounts, scoped to a tenant and a
// single currency.
type Account struct {
	ID        string
	TenantID  string
	Type      AccountType
	ScopeRef  string
	Currency  string
	CreatedAt time.Time
}

// NewAccount validates and builds an account.
func NewAccount(id, tenantID string, accountType AccountType, scopeRef, currency string, now time.Time) (Account, error) {
	if id == "" || tenantID == "" || strings.TrimSpace(scopeRef) == "" {
		return Account{}, fmt.Errorf("%w: account id, tenant and scope are required", ErrInvalidArgument)
	}
	if !accountType.IsValid() {
		return Account{}, fmt.Errorf("%w: %q", ErrInvalidAccountType, accountType)
	}
	if _, err := ParseCurrency(currency); err != nil {
		return Account{}, err
	}
	return Account{
		ID:        id,
		TenantID:  tenantID,
		Type:      accountType,
		ScopeRef:  scopeRef,
		Currency:  currency,
		CreatedAt: now.UTC(),
	}, nil
}
