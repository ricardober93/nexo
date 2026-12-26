package domain

import "testing"

func BenchmarkNewJournalEntryCaptureWithFee(b *testing.B) {
	amount, err := NewMoney(100000, "EUR")
	if err != nil {
		b.Fatal(err)
	}
	fee, err := NewMoney(3000, "EUR")
	if err != nil {
		b.Fatal(err)
	}
	net, err := NewMoney(97000, "EUR")
	if err != nil {
		b.Fatal(err)
	}
	postings := []Posting{
		{ID: "pst_1", AccountID: "lac_provider_clearing", Direction: DirectionDebit, Amount: amount},
		{ID: "pst_2", AccountID: "lac_merchant_payable", Direction: DirectionCredit, Amount: net},
		{ID: "pst_3", AccountID: "lac_fee_revenue", Direction: DirectionCredit, Amount: fee},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := NewJournalEntry("lje_bench", "ten_bench", string(SourceCapture), "att_bench", "", "capture", postings); err != nil {
			b.Fatal(err)
		}
	}
}
