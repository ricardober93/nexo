package application

import "github.com/ricardober93/nexo/internal/ledger/domain"

// RefundFeeReversal returns the fee to reverse for a refund using integer
// arithmetic. It is a thin application-facing alias of the domain rule.
func RefundFeeReversal(capturedFee, capturedAmount, alreadyRefunded, alreadyReversedFee, refundAmount domain.Money) (domain.Money, error) {
	return domain.RefundFeeReversal(capturedFee, capturedAmount, alreadyRefunded, alreadyReversedFee, refundAmount)
}
