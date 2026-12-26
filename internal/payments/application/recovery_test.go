package application

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

func newRecovery(t *testing.T, h *harness, metrics *IdempotencyMetrics) *RecoveryService {
	t.Helper()
	svc, err := NewRecoveryService(RecoveryDependencies{
		Idempotency:        h.idempotency,
		ProviderOperations: h.providerOps,
		Payments:           h.payments,
		Attempts:           h.attempts,
		History:            h.history,
		Refunds:            h.refunds,
		Events:             h.events,
		Gateway:            h.gateway,
		UnitOfWork:         h.uow,
		Clock:              h.clock,
		IDs:                h.ids,
		Presenter:          fakePresenter{},
		Ledger:             h.ledger,
		Fees:               h.fees,
		OwnerID:            "worker-1",
		LeaseTTL:           time.Minute,
		RetryDelay:         10 * time.Second,
		Metrics:            metrics,
	})
	if err != nil {
		t.Fatalf("NewRecoveryService() unexpected error = %v", err)
	}
	return svc
}

func seedPendingAuthorization(t *testing.T, h *harness, key string) (domain.PaymentIntent, string) {
	t.Helper()
	ctx := context.Background()
	created := h.createPayment(t)

	attemptID := "att_pending"
	current, err := h.payments.Get(ctx, "ten_1", created.ID)
	if err != nil {
		t.Fatalf("Get() unexpected error = %v", err)
	}
	if err := current.BeginAuthorization(attemptID, fixedNow); err != nil {
		t.Fatalf("BeginAuthorization() unexpected error = %v", err)
	}
	if err := h.payments.Update(ctx, current, created.Version); err != nil {
		t.Fatalf("Update() unexpected error = %v", err)
	}

	attempt, err := domain.NewPaymentAttempt(attemptID, "ten_1", created.ID, "stub", domain.OperationAuthorize, fixedNow)
	if err != nil {
		t.Fatalf("NewPaymentAttempt() unexpected error = %v", err)
	}
	if err := h.attempts.Create(ctx, attempt); err != nil {
		t.Fatalf("attempt Create() unexpected error = %v", err)
	}

	requestHash, err := CanonicalPayloadHash(providerAuthorizePayload{
		ProviderID: "stub",
		PaymentID:  created.ID,
		Reference:  created.Reference,
		Amount:     moneyPayload{MinorUnits: created.Amount.MinorUnits, Currency: string(created.Amount.Currency)},
	})
	if err != nil {
		t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
	}
	if err := h.providerOps.Create(ctx, ProviderOperation{
		ID:             "pop_pending",
		TenantID:       "ten_1",
		PaymentID:      created.ID,
		AttemptID:      attemptID,
		ProviderID:     "stub",
		Type:           domain.OperationAuthorize,
		IdempotencyKey: providerIdempotencyKey(attemptID),
		RequestHash:    requestHash,
		State:          ProviderOperationPending,
		StartedAt:      fixedNow,
	}); err != nil {
		t.Fatalf("provider operation Create() unexpected error = %v", err)
	}

	payloadHash, err := CanonicalPayloadHash(authorizePayload{PaymentID: created.ID})
	if err != nil {
		t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
	}
	expiredLease := fixedNow.Add(-time.Minute)
	h.idempotency.items[idempotencyStorageKey("ten_1", OperationAuthorizePayment, key)] = IdempotencyRecord{
		TenantID:       "ten_1",
		Operation:      OperationAuthorizePayment,
		Key:            key,
		RequestHash:    payloadHash,
		State:          IdempotencyInProgress,
		ResourceID:     created.ID,
		CreatedAt:      fixedNow,
		ExpiresAt:      fixedNow.Add(time.Hour),
		OwnerID:        "api",
		LeaseExpiresAt: &expiredLease,
	}
	return current, attemptID
}

func TestRecoverySelectsOnlyExpiredLeases(t *testing.T) {
	h := newHarness(t)
	expiredLease := fixedNow.Add(-time.Minute)
	activeLease := fixedNow.Add(time.Minute)

	h.idempotency.items[idempotencyStorageKey("ten_1", OperationCreatePayment, "expired")] = IdempotencyRecord{
		TenantID:       "ten_1",
		Operation:      OperationCreatePayment,
		Key:            "expired",
		State:          IdempotencyInProgress,
		CreatedAt:      fixedNow,
		ExpiresAt:      fixedNow.Add(time.Hour),
		OwnerID:        "api-old",
		LeaseExpiresAt: &expiredLease,
	}
	h.idempotency.items[idempotencyStorageKey("ten_1", OperationCreatePayment, "active")] = IdempotencyRecord{
		TenantID:       "ten_1",
		Operation:      OperationCreatePayment,
		Key:            "active",
		State:          IdempotencyInProgress,
		CreatedAt:      fixedNow,
		ExpiresAt:      fixedNow.Add(time.Hour),
		OwnerID:        "api",
		LeaseExpiresAt: &activeLease,
		Attempts:       2,
	}
	h.idempotency.items[idempotencyStorageKey("ten_1", OperationCreatePayment, "completed")] = IdempotencyRecord{
		TenantID:  "ten_1",
		Operation: OperationCreatePayment,
		Key:       "completed",
		State:     IdempotencyCompleted,
		CreatedAt: fixedNow,
		ExpiresAt: fixedNow.Add(time.Hour),
	}

	recovery := newRecovery(t, h, nil)
	report, err := recovery.RecoverPending(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecoverPending() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.StillUnknown != 1 || report.Completed != 0 {
		t.Fatalf("report = %+v, want Scanned=1 StillUnknown=1", report)
	}

	expired := h.idempotency.items[idempotencyStorageKey("ten_1", OperationCreatePayment, "expired")]
	if expired.Attempts != 1 {
		t.Fatalf("expired attempts = %d, want 1", expired.Attempts)
	}
	if expired.OwnerID != "" {
		t.Fatalf("expired owner = %q, want released", expired.OwnerID)
	}
	if expired.LeaseExpiresAt == nil || !expired.LeaseExpiresAt.Equal(fixedNow.Add(10*time.Second)) {
		t.Fatalf("expired lease = %v, want %v", expired.LeaseExpiresAt, fixedNow.Add(10*time.Second))
	}
	active := h.idempotency.items[idempotencyStorageKey("ten_1", OperationCreatePayment, "active")]
	if active.Attempts != 2 || active.OwnerID != "api" {
		t.Fatalf("active record changed: %+v", active)
	}
	completed := h.idempotency.items[idempotencyStorageKey("ten_1", OperationCreatePayment, "completed")]
	if completed.Attempts != 0 || completed.State != IdempotencyCompleted {
		t.Fatalf("completed record changed: %+v", completed)
	}
}

func TestRecoveryResolvesFromProviderEvidence(t *testing.T) {
	h := newHarness(t)
	payment, attemptID := seedPendingAuthorization(t, h, "recover-key")
	h.gateway.statusResults = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "ref_recovered",
	}}
	metrics := NewIdempotencyMetrics()
	recovery := newRecovery(t, h, metrics)

	report, err := recovery.RecoverPending(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecoverPending() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.Retried != 0 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v", report)
	}
	if len(h.gateway.statusCalls) != 1 {
		t.Fatalf("status calls = %d, want 1", len(h.gateway.statusCalls))
	}
	statusReq := h.gateway.statusCalls[0]
	if statusReq.ProviderID != "stub" || statusReq.IdempotencyKey != attemptID {
		t.Fatalf("status request = %+v", statusReq)
	}
	if len(h.gateway.calls) != 0 {
		t.Fatalf("authorize retries = %d, want 0", len(h.gateway.calls))
	}
	for i, open := range h.gateway.txOpenDuringCall {
		if open != 0 {
			t.Fatalf("provider call %d happened inside a transaction (%d open)", i, open)
		}
	}

	current, err := h.payments.Get(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("Get() unexpected error = %v", err)
	}
	if current.Status != domain.PaymentAuthorized || current.Version != 3 || current.PendingAttemptID != "" {
		t.Fatalf("payment = %+v, want AUTHORIZED/3 without pending operation", current)
	}
	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", attemptID)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Status != domain.AttemptSucceeded || attempt.ProviderReference != "ref_recovered" {
		t.Fatalf("attempt = %+v", attempt)
	}
	op := h.providerOps.items[providerOpKey("ten_1", attemptID)]
	if op.State != ProviderOperationSucceeded || op.ProviderReference != "ref_recovered" || op.FinishedAt == nil {
		t.Fatalf("provider operation = %+v", op)
	}
	rec := h.idempotency.items[idempotencyStorageKey("ten_1", OperationAuthorizePayment, "recover-key")]
	if rec.State != IdempotencyCompleted || rec.ResponseStatus != 200 || rec.Attempts != 1 || rec.OwnerID != "" || rec.LeaseExpiresAt != nil {
		t.Fatalf("idempotency record = %+v", rec)
	}
	wantBody := []byte(fmt.Sprintf("authorized:%s:AUTHORIZED:3", payment.ID))
	if !bytes.Equal(rec.ResponseBody, wantBody) {
		t.Fatalf("stored body = %q, want %q", rec.ResponseBody, wantBody)
	}
	last := h.history.transitions[len(h.history.transitions)-1]
	if last.Reason != "recovery_authorization_succeeded" || last.To != domain.PaymentAuthorized {
		t.Fatalf("last transition = %+v", last)
	}
	snapshot := metrics.Snapshot()
	if snapshot.KeysRecovered != 1 || snapshot.KeysInProgress != 0 {
		t.Fatalf("metrics snapshot = %+v", snapshot)
	}
}

func TestRecoveryRetriesOperationNeverSeenByProvider(t *testing.T) {
	h := newHarness(t)
	payment, attemptID := seedPendingAuthorization(t, h, "retry-key")
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusNotFound}}
	h.gateway.results = []providers.OperationResult{authorizeSuccess}
	metrics := NewIdempotencyMetrics()
	recovery := newRecovery(t, h, metrics)

	report, err := recovery.RecoverPending(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecoverPending() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.Retried != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v", report)
	}
	if len(h.gateway.statusCalls) != 1 || h.gateway.statusCalls[0].IdempotencyKey != attemptID {
		t.Fatalf("status calls = %+v", h.gateway.statusCalls)
	}
	if len(h.gateway.calls) != 1 {
		t.Fatalf("authorize retries = %d, want 1", len(h.gateway.calls))
	}
	retryReq := h.gateway.calls[0]
	if retryReq.IdempotencyKey != attemptID || retryReq.PaymentID != payment.ID || retryReq.Amount.MinorUnits != payment.Amount.MinorUnits {
		t.Fatalf("retry request = %+v", retryReq)
	}
	current, err := h.payments.Get(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("Get() unexpected error = %v", err)
	}
	if current.Status != domain.PaymentAuthorized {
		t.Fatalf("payment status = %s, want AUTHORIZED", current.Status)
	}
	op := h.providerOps.items[providerOpKey("ten_1", attemptID)]
	if op.State != ProviderOperationSucceeded || op.ProviderReference != "ref_auth" {
		t.Fatalf("provider operation = %+v", op)
	}
	rec := h.idempotency.items[idempotencyStorageKey("ten_1", OperationAuthorizePayment, "retry-key")]
	if rec.State != IdempotencyCompleted || rec.ResponseStatus != 200 {
		t.Fatalf("idempotency record = %+v", rec)
	}
	snapshot := metrics.Snapshot()
	if snapshot.KeysRecovered != 1 || snapshot.KeysRetried != 1 {
		t.Fatalf("metrics snapshot = %+v", snapshot)
	}
}

func TestRecoveryRetriesWhenStatusQueryHasNoEffect(t *testing.T) {
	h := newHarness(t)
	_, attemptID := seedPendingAuthorization(t, h, "no-effect-key")
	h.gateway.statusErrs = []error{&providers.Error{
		Class:   providers.ErrorClassNoEffect,
		Code:    "NOT_FOUND",
		Message: "provider has no record",
	}}
	h.gateway.results = []providers.OperationResult{authorizeSuccess}
	recovery := newRecovery(t, h, nil)

	report, err := recovery.RecoverPending(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecoverPending() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.Retried != 1 {
		t.Fatalf("report = %+v", report)
	}
	if len(h.gateway.calls) != 1 || h.gateway.calls[0].IdempotencyKey != attemptID {
		t.Fatalf("authorize calls = %+v", h.gateway.calls)
	}
}

func TestRecoveryReleasesLeaseWhenProviderStillUnknown(t *testing.T) {
	h := newHarness(t)
	payment, attemptID := seedPendingAuthorization(t, h, "unknown-key")
	h.gateway.statusResults = []providers.OperationResult{{
		Status:       providers.StatusUnknown,
		FailureClass: providers.FailureUnknownOutcome,
	}}
	metrics := NewIdempotencyMetrics()
	recovery := newRecovery(t, h, metrics)

	report, err := recovery.RecoverPending(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecoverPending() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 0 || report.Retried != 0 || report.StillUnknown != 1 {
		t.Fatalf("report = %+v", report)
	}
	if len(h.gateway.calls) != 0 {
		t.Fatalf("authorize retries = %d, want 0", len(h.gateway.calls))
	}
	current, err := h.payments.Get(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("Get() unexpected error = %v", err)
	}
	if current.Status != domain.PaymentProcessing {
		t.Fatalf("payment status = %s, want PROCESSING", current.Status)
	}
	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", attemptID)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Status != domain.AttemptPending {
		t.Fatalf("attempt status = %s, want PENDING", attempt.Status)
	}
	op := h.providerOps.items[providerOpKey("ten_1", attemptID)]
	if op.State != ProviderOperationPending {
		t.Fatalf("provider operation state = %s, want PENDING", op.State)
	}
	rec := h.idempotency.items[idempotencyStorageKey("ten_1", OperationAuthorizePayment, "unknown-key")]
	if rec.State != IdempotencyInProgress || rec.Attempts != 1 || rec.OwnerID != "" {
		t.Fatalf("idempotency record = %+v", rec)
	}
	if rec.LeaseExpiresAt == nil || !rec.LeaseExpiresAt.Equal(fixedNow.Add(10*time.Second)) {
		t.Fatalf("released lease = %v, want %v", rec.LeaseExpiresAt, fixedNow.Add(10*time.Second))
	}
	snapshot := metrics.Snapshot()
	if snapshot.KeysStillUnknown != 1 || snapshot.KeysInProgress != 1 {
		t.Fatalf("metrics snapshot = %+v", snapshot)
	}
}

func TestRecoveryDoesNotReleaseLeaseOwnedByAnotherWorker(t *testing.T) {
	h := newHarness(t)
	seedPendingAuthorization(t, h, "owned-key")
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusUnknown}}

	storageKey := idempotencyStorageKey("ten_1", OperationAuthorizePayment, "owned-key")
	reclaimedLease := fixedNow.Add(time.Hour)
	h.gateway.statusHook = func() {
		rec := h.idempotency.items[storageKey]
		rec.OwnerID = "worker-2"
		rec.LeaseExpiresAt = &reclaimedLease
		h.idempotency.items[storageKey] = rec
	}
	recovery := newRecovery(t, h, nil)

	report, err := recovery.RecoverPending(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecoverPending() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.StillUnknown != 1 {
		t.Fatalf("report = %+v", report)
	}
	rec := h.idempotency.items[storageKey]
	if rec.OwnerID != "worker-2" || rec.LeaseExpiresAt == nil || !rec.LeaseExpiresAt.Equal(reclaimedLease) {
		t.Fatalf("lease reclaimed by another worker was overwritten: %+v", rec)
	}
}

func TestResolveUnknownAuthorizedFromProviderStatus(t *testing.T) {
	h, payment := unknownAuthorizationHarness(t, "unknown-resolve-auth")
	attemptBefore, err := h.attempts.LatestByPayment(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("LatestByPayment() unexpected error = %v", err)
	}
	attemptID := attemptBefore.ID
	h.gateway.statusResults = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "ref_unknown_auth",
	}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveUnknown(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveUnknown() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Resolved != 1 || report.Completed != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v, want Scanned=1 Resolved=1", report)
	}
	if len(h.gateway.calls) != 1 {
		t.Fatalf("authorize calls = %d, want 1 (no second charge)", len(h.gateway.calls))
	}
	if len(h.gateway.statusCalls) != 1 {
		t.Fatalf("status calls = %d, want 1", len(h.gateway.statusCalls))
	}
	statusReq := h.gateway.statusCalls[0]
	if statusReq.ProviderID != "stub" || statusReq.IdempotencyKey != attemptID {
		t.Fatalf("status request = %+v, want key %s", statusReq, attemptID)
	}
	current, err := h.payments.Get(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("Get() unexpected error = %v", err)
	}
	if current.Status != domain.PaymentAuthorized {
		t.Fatalf("payment = %+v, want AUTHORIZED", current)
	}
	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", attemptID)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Status != domain.AttemptSucceeded || attempt.ProviderReference != "ref_unknown_auth" {
		t.Fatalf("attempt = %+v", attempt)
	}
	op := h.providerOps.items[providerOpKey("ten_1", attemptID)]
	if op.State != ProviderOperationSucceeded || op.ProviderReference != "ref_unknown_auth" {
		t.Fatalf("provider operation = %+v", op)
	}
	rec := h.idempotency.items[idempotencyStorageKey("ten_1", OperationAuthorizePayment, "unknown-resolve-auth")]
	if rec.State != IdempotencyCompleted || rec.ResponseStatus != 200 || rec.OwnerID != "" || rec.LeaseExpiresAt != nil {
		t.Fatalf("idempotency record = %+v", rec)
	}
	wantBody := []byte(fmt.Sprintf("authorized:%s:AUTHORIZED:%d", payment.ID, current.Version))
	if !bytes.Equal(rec.ResponseBody, wantBody) {
		t.Fatalf("stored body = %q, want %q", rec.ResponseBody, wantBody)
	}
	last := h.history.transitions[len(h.history.transitions)-1]
	if last.Reason != "recovery_authorization_succeeded" || last.To != domain.PaymentAuthorized {
		t.Fatalf("last transition = %+v", last)
	}
	// A second run does not reclaim the resolved record.
	second, err := recovery.ResolveUnknown(context.Background(), 10)
	if err != nil || second.Scanned != 0 {
		t.Fatalf("second ResolveUnknown() = %+v, %v, want Scanned=0", second, err)
	}
}

func TestResolveUnknownNotFoundFailsAttemptAndReleasesLease(t *testing.T) {
	h, payment := unknownAuthorizationHarness(t, "unknown-resolve-not-found")
	attemptBefore, err := h.attempts.LatestByPayment(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("LatestByPayment() unexpected error = %v", err)
	}
	attemptID := attemptBefore.ID
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusNotFound}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveUnknown(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveUnknown() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Resolved != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v, want Resolved=1", report)
	}
	current, err := h.payments.Get(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("Get() unexpected error = %v", err)
	}
	if current.Status != domain.PaymentFailed {
		t.Fatalf("payment = %+v, want FAILED", current)
	}
	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", attemptID)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Status != domain.AttemptFailed || attempt.FailureClass != domain.FailureUnavailable {
		t.Fatalf("attempt = %+v, want FAILED UNAVAILABLE", attempt)
	}
	if len(h.gateway.calls) != 1 {
		t.Fatalf("authorize calls = %d, want 1 (no re-send)", len(h.gateway.calls))
	}
}

func TestResolveUnknownUncertainReleasesLeaseForRetry(t *testing.T) {
	h, payment := unknownAuthorizationHarness(t, "unknown-resolve-uncertain")
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusUnknown}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveUnknown(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveUnknown() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Resolved != 0 || report.StillUnknown != 1 {
		t.Fatalf("report = %+v, want StillUnknown=1", report)
	}
	current, err := h.payments.Get(context.Background(), "ten_1", payment.ID)
	if err != nil || current.Status != domain.PaymentUnknown {
		t.Fatalf("payment = %+v, %v, want UNKNOWN", current, err)
	}
	rec := h.idempotency.items[idempotencyStorageKey("ten_1", OperationAuthorizePayment, "unknown-resolve-uncertain")]
	if rec.OwnerID != "" || rec.LeaseExpiresAt == nil || !rec.LeaseExpiresAt.Equal(fixedNow.Add(10*time.Second)) {
		t.Fatalf("idempotency record after uncertain resolution = %+v", rec)
	}
	second, err := recovery.ResolveUnknown(context.Background(), 10)
	if err != nil || second.Scanned != 0 {
		t.Fatalf("second ResolveUnknown() = %+v, %v, want Scanned=0 while lease active", second, err)
	}
}
