package application

import "testing"

func BenchmarkCanonicalPayloadHash(b *testing.B) {
	payload := createPaymentPayload{
		MerchantID: "mer_bench",
		Amount:     moneyPayload{MinorUnits: 12345, Currency: "EUR"},
		Reference:  "order-bench",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CanonicalPayloadHash(payload); err != nil {
			b.Fatal(err)
		}
	}
}
