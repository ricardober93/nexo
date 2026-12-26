package application

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

func (s *PaymentService) resolvePaymentFromEvidence(ctx context.Context, cmd ResolvePaymentCommand) error {
	if cmd.TenantID == "" || cmd.PaymentID == "" {
		return fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	outcome := strings.ToUpper(strings.TrimSpace(cmd.Outcome))
	if outcome != "AUTHORIZED" && outcome != "CAPTURED" && outcome != "FAILED" {
		return fmt.Errorf("%w: unsupported payment evidence outcome %q", domain.ErrInvalidArgument, cmd.Outcome)
	}
	requestedOp, err := parseEvidenceOperation(cmd.Operation)
	if err != nil {
		return err
	}
	return s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		payment, err := s.payments.Get(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		attempt, err := s.attempts.LatestByPayment(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		op := requestedOp
		if op == "" {
			op = attempt.Operation
		}
		if attempt.Operation != op {
			return fmt.Errorf("%w: latest attempt is %s, not %s", ErrEvidenceConflict, attempt.Operation, op)
		}
		desired := desiredEvidenceStatus(op, outcome)
		if desired == "" {
			return fmt.Errorf("%w: outcome %s does not match operation %s", domain.ErrInvalidArgument, outcome, op)
		}
		if payment.Status == desired {
			return nil
		}
		if payment.Status != domain.PaymentUnknown {
			return fmt.Errorf("%w: payment is in status %s, not UNKNOWN", ErrEvidenceConflict, payment.Status)
		}
		var result domain.AttemptResult
		if outcome == "FAILED" {
			failureClass := attempt.FailureClass
			if !failureClass.IsValid() || failureClass == domain.FailureUnknownOutcome {
				failureClass = domain.FailureDeclined
			}
			result = domain.AttemptResult{Status: domain.AttemptFailed, FailureClass: failureClass}
		} else {
			reference := strings.TrimSpace(cmd.ProviderReference)
			if reference == "" {
				reference = attempt.ProviderReference
			}
			if reference == "" {
				return fmt.Errorf("%w: provider reference is required for %s evidence", domain.ErrInvalidArgument, outcome)
			}
			result = domain.AttemptResult{Status: domain.AttemptSucceeded, ProviderReference: reference}
		}
		now := s.clock.Now()
		_, err = settleAttemptTx(ctx, s.settlementDeps(), now, cmd.TenantID, payment.ID, attempt.ID, "evidence", result,
			func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
				return p.ApplyEvidence(op, r, now)
			}, nil)
		return err
	})
}

func parseEvidenceOperation(raw string) (domain.AttemptOperation, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case "AUTHORIZE", "AUTHORIZATION":
		return domain.OperationAuthorize, nil
	case "CAPTURE":
		return domain.OperationCapture, nil
	case "CANCEL", "CANCELLATION":
		return domain.OperationCancel, nil
	default:
		return "", fmt.Errorf("%w: unsupported evidence operation %q", domain.ErrInvalidArgument, raw)
	}
}

func desiredEvidenceStatus(op domain.AttemptOperation, outcome string) domain.PaymentStatus {
	switch outcome {
	case "AUTHORIZED":
		if op == domain.OperationAuthorize {
			return domain.PaymentAuthorized
		}
	case "CAPTURED":
		if op == domain.OperationCapture {
			return domain.PaymentCaptured
		}
	case "FAILED":
		switch op {
		case domain.OperationAuthorize:
			return domain.PaymentFailed
		case domain.OperationCapture, domain.OperationCancel:
			return domain.PaymentAuthorized
		}
	}
	return ""
}
