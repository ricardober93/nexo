package domain

import "testing"

func TestCompareClassifiesDiscrepancies(t *testing.T) {
	internal := []InternalOperation{
		{PaymentID: "pay_match", ProviderReference: "ref_match", IdempotencyKey: "key_match", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
		{PaymentID: "pay_status", ProviderReference: "ref_status", IdempotencyKey: "key_status", Operation: "AUTHORIZE", Status: "UNKNOWN", Currency: "EUR", AmountMinor: 100000},
		{PaymentID: "pay_amount", ProviderReference: "ref_amount", IdempotencyKey: "key_amount", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 90000},
		{PaymentID: "pay_currency", ProviderReference: "ref_currency", IdempotencyKey: "key_currency", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "USD", AmountMinor: 100000},
		{PaymentID: "pay_missing_ext", ProviderReference: "", IdempotencyKey: "key_missing_ext", Operation: "CAPTURE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
		{PaymentID: "pay_key_match", ProviderReference: "", IdempotencyKey: "key_match_fallback", Operation: "CAPTURE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
	}
	external := []ExternalOperation{
		{ProviderID: "alpha-pay", ProviderReference: "ref_match", IdempotencyKey: "key_match", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
		{ProviderID: "alpha-pay", ProviderReference: "ref_status", IdempotencyKey: "key_status", Operation: "AUTHORIZE", Status: "FAILED", Currency: "EUR", AmountMinor: 100000},
		{ProviderID: "alpha-pay", ProviderReference: "ref_amount", IdempotencyKey: "key_amount", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
		{ProviderID: "alpha-pay", ProviderReference: "ref_currency", IdempotencyKey: "key_currency", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
		{ProviderID: "alpha-pay", ProviderReference: "", IdempotencyKey: "key_match_fallback", Operation: "CAPTURE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 100000},
		{ProviderID: "alpha-pay", ProviderReference: "ref_external_only", IdempotencyKey: "key_external_only", Operation: "REFUND", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 25000},
	}

	got := Compare("alpha-pay", internal, external)
	byType := map[DiscrepancyType]int{}
	for _, d := range got {
		byType[d.Type]++
	}
	if byType[DiscrepancyStatusMismatch] != 1 || byType[DiscrepancyAmountMismatch] != 1 ||
		byType[DiscrepancyCurrencyMismatch] != 1 || byType[DiscrepancyMissingExternal] != 1 ||
		byType[DiscrepancyMissingInternal] != 1 || len(got) != 5 {
		t.Fatalf("discrepancies = %+v, counts = %+v", got, byType)
	}
	for _, d := range got {
		if d.Status != DiscrepancyOpen || d.ProviderID != "alpha-pay" {
			t.Fatalf("discrepancy status/provider = %+v", d)
		}
	}
	// The operation matched by idempotency key produces no discrepancy.
	if matched := MatchedCount(internal, got); matched != 2 {
		t.Fatalf("MatchedCount() = %d, want 2", matched)
	}
}

func TestCompareMatchesByProviderReferenceEvenWithoutKey(t *testing.T) {
	internal := []InternalOperation{{PaymentID: "pay_1", ProviderReference: "ref_1", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 1000}}
	external := []ExternalOperation{{ProviderReference: "ref_1", IdempotencyKey: "different", Operation: "AUTHORIZE", Status: "SUCCEEDED", Currency: "EUR", AmountMinor: 1000}}
	if got := Compare("alpha-pay", internal, external); len(got) != 0 {
		t.Fatalf("Compare() = %+v, want no discrepancies", got)
	}
	if matched := MatchedCount(internal, nil); matched != 1 {
		t.Fatalf("MatchedCount() = %d, want 1", matched)
	}
}
