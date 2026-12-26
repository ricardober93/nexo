package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

var fixedNow = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

type seqIDs struct{ n int }

func (g *seqIDs) NewID(prefix string) string {
	g.n++
	return fmt.Sprintf("%s_%d", prefix, g.n)
}

type fakePayments struct {
	items map[string]domain.PaymentIntent
}

func newFakePayments() *fakePayments {
	return &fakePayments{items: map[string]domain.PaymentIntent{}}
}

func paymentKey(tenantID, id string) string { return tenantID + "/" + id }

func (r *fakePayments) Create(_ context.Context, p domain.PaymentIntent) error {
	if _, ok := r.items[paymentKey(p.TenantID, p.ID)]; ok {
		return fmt.Errorf("duplicate payment %s", p.ID)
	}
	r.items[paymentKey(p.TenantID, p.ID)] = p
	return nil
}

func (r *fakePayments) Get(_ context.Context, tenantID, id string) (domain.PaymentIntent, error) {
	p, ok := r.items[paymentKey(tenantID, id)]
	if !ok {
		return domain.PaymentIntent{}, ErrPaymentNotFound
	}
	return p, nil
}

func (r *fakePayments) GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error) {
	return r.Get(ctx, tenantID, id)
}

func (r *fakePayments) Update(_ context.Context, p domain.PaymentIntent, expectedVersion int64) error {
	current, ok := r.items[paymentKey(p.TenantID, p.ID)]
	if !ok {
		return ErrPaymentNotFound
	}
	if current.Version != expectedVersion {
		return ErrVersionConflict
	}
	r.items[paymentKey(p.TenantID, p.ID)] = p
	return nil
}

func (r *fakePayments) ConfirmedStats(_ context.Context, _, _, _ string, _, _ time.Time) (int64, int64, error) {
	return 0, 0, nil
}

func (r *fakePayments) List(_ context.Context, tenantID string, filter PaymentFilter, after *PaymentCursor, limit int) ([]domain.PaymentIntent, error) {
	var out []domain.PaymentIntent
	for _, p := range r.items {
		if p.TenantID != tenantID {
			continue
		}
		if filter.Status != "" && string(p.Status) != filter.Status {
			continue
		}
		if filter.MerchantID != "" && p.MerchantID != filter.MerchantID {
			continue
		}
		if filter.CreatedFrom != nil && p.CreatedAt.Before(*filter.CreatedFrom) {
			continue
		}
		if filter.CreatedTo != nil && !p.CreatedAt.Before(*filter.CreatedTo) {
			continue
		}
		if after != nil {
			if p.CreatedAt.After(after.CreatedAt) {
				continue
			}
			if p.CreatedAt.Equal(after.CreatedAt) && p.ID >= after.ID {
				continue
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakePayments) ReserveRefund(_ context.Context, tenantID, paymentID string, amount domain.Money, now time.Time) (domain.PaymentIntent, error) {
	current, ok := r.items[paymentKey(tenantID, paymentID)]
	if !ok {
		return domain.PaymentIntent{}, ErrPaymentNotFound
	}
	if err := current.ReserveRefund("ref_fake", amount, now); err != nil {
		return domain.PaymentIntent{}, err
	}
	r.items[paymentKey(tenantID, paymentID)] = current
	return current, nil
}

type fakeRefunds struct {
	items map[string]domain.Refund
}

func newFakeRefunds() *fakeRefunds {
	return &fakeRefunds{items: map[string]domain.Refund{}}
}

func refundKey(tenantID, id string) string { return tenantID + "/" + id }

func (r *fakeRefunds) Create(_ context.Context, refund domain.Refund) error {
	if _, ok := r.items[refundKey(refund.TenantID, refund.ID)]; ok {
		return fmt.Errorf("duplicate refund %s", refund.ID)
	}
	r.items[refundKey(refund.TenantID, refund.ID)] = refund
	return nil
}

func (r *fakeRefunds) Get(_ context.Context, tenantID, id string) (domain.Refund, error) {
	refund, ok := r.items[refundKey(tenantID, id)]
	if !ok {
		return domain.Refund{}, ErrRefundNotFound
	}
	return refund, nil
}

func (r *fakeRefunds) GetForUpdate(ctx context.Context, tenantID, id string) (domain.Refund, error) {
	return r.Get(ctx, tenantID, id)
}

func (r *fakeRefunds) Update(_ context.Context, refund domain.Refund) error {
	if _, ok := r.items[refundKey(refund.TenantID, refund.ID)]; !ok {
		return ErrRefundNotFound
	}
	r.items[refundKey(refund.TenantID, refund.ID)] = refund
	return nil
}

func (r *fakeRefunds) ListByPayment(_ context.Context, tenantID, paymentID string, after *RefundCursor, limit int) ([]domain.Refund, error) {
	var out []domain.Refund
	for _, refund := range r.items {
		if refund.TenantID != tenantID || refund.PaymentID != paymentID {
			continue
		}
		if after != nil {
			if refund.CreatedAt.Before(after.CreatedAt) {
				continue
			}
			if refund.CreatedAt.Equal(after.CreatedAt) && refund.ID <= after.ID {
				continue
			}
		}
		out = append(out, refund)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeRefunds) ListSucceededByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.Refund, error) {
	all, err := r.ListByPayment(ctx, tenantID, paymentID, nil, 0)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Refund, 0, len(all))
	for _, refund := range all {
		if refund.Status == domain.RefundSucceeded {
			out = append(out, refund)
		}
	}
	return out, nil
}

func (r *fakeRefunds) ListOpenRefunds(_ context.Context, limit int) ([]domain.Refund, error) {
	out := make([]domain.Refund, 0)
	for _, refund := range r.items {
		if refund.Status == domain.RefundUnknown || refund.Status == domain.RefundProcessing {
			out = append(out, refund)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type fakeEventPublisher struct {
	events []Event
	err    error
}

func (p *fakeEventPublisher) Publish(_ context.Context, events ...Event) error {
	if p.err != nil {
		return p.err
	}
	p.events = append(p.events, events...)
	return nil
}

type fakeAttempts struct {
	items map[string]domain.PaymentAttempt
}

func newFakeAttempts() *fakeAttempts {
	return &fakeAttempts{items: map[string]domain.PaymentAttempt{}}
}

func attemptKey(tenantID, id string) string { return tenantID + "/" + id }

func (r *fakeAttempts) Create(_ context.Context, a domain.PaymentAttempt) error {
	if _, ok := r.items[attemptKey(a.TenantID, a.ID)]; ok {
		return fmt.Errorf("duplicate attempt %s", a.ID)
	}
	r.items[attemptKey(a.TenantID, a.ID)] = a
	return nil
}

func (r *fakeAttempts) GetForUpdate(_ context.Context, tenantID, id string) (domain.PaymentAttempt, error) {
	a, ok := r.items[attemptKey(tenantID, id)]
	if !ok {
		return domain.PaymentAttempt{}, ErrAttemptNotFound
	}
	return a, nil
}

func (r *fakeAttempts) Update(_ context.Context, a domain.PaymentAttempt) error {
	if _, ok := r.items[attemptKey(a.TenantID, a.ID)]; !ok {
		return ErrAttemptNotFound
	}
	r.items[attemptKey(a.TenantID, a.ID)] = a
	return nil
}

func (r *fakeAttempts) LatestByPayment(ctx context.Context, tenantID, paymentID string) (domain.PaymentAttempt, error) {
	all, err := r.ListByPayment(ctx, tenantID, paymentID, nil, 0)
	if err != nil {
		return domain.PaymentAttempt{}, err
	}
	if len(all) == 0 {
		return domain.PaymentAttempt{}, ErrAttemptNotFound
	}
	return all[len(all)-1], nil
}

func (r *fakeAttempts) AuthorizationProvider(ctx context.Context, tenantID, paymentID string) (string, error) {
	all, err := r.ListByPayment(ctx, tenantID, paymentID, nil, 0)
	if err != nil {
		return "", err
	}
	for i := len(all) - 1; i >= 0; i-- {
		a := all[i]
		if a.Operation == domain.OperationAuthorize && a.Status == domain.AttemptSucceeded {
			return a.ProviderID, nil
		}
	}
	return "", ErrAttemptNotFound
}

func (r *fakeAttempts) ListByPayment(_ context.Context, tenantID, paymentID string, after *AttemptCursor, limit int) ([]domain.PaymentAttempt, error) {
	var out []domain.PaymentAttempt
	for _, a := range r.items {
		if a.TenantID != tenantID || a.PaymentID != paymentID {
			continue
		}
		if after != nil {
			if a.CreatedAt.Before(after.CreatedAt) {
				continue
			}
			if a.CreatedAt.Equal(after.CreatedAt) && a.ID <= after.ID {
				continue
			}
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type fakeHistory struct{ transitions []domain.StatusTransition }

func (r *fakeHistory) Append(_ context.Context, t domain.StatusTransition) error {
	r.transitions = append(r.transitions, t)
	return nil
}

func (r *fakeHistory) ListByPayment(_ context.Context, tenantID, paymentID string) ([]domain.StatusTransition, error) {
	out := make([]domain.StatusTransition, 0)
	for _, t := range r.transitions {
		if t.TenantID == tenantID && t.PaymentID == paymentID {
			out = append(out, t)
		}
	}
	return out, nil
}

type fakeMerchants struct{ exists map[string]bool }

func (m *fakeMerchants) Exists(_ context.Context, tenantID, merchantID string) (bool, error) {
	return m.exists[tenantID+"/"+merchantID], nil
}

type fakeUnitOfWork struct {
	open    int
	maxOpen int
}

func (u *fakeUnitOfWork) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	u.open++
	if u.open > u.maxOpen {
		u.maxOpen = u.open
	}
	defer func() { u.open-- }()
	return fn(ctx)
}

func (u *fakeUnitOfWork) WithinTenantTx(ctx context.Context, tenantID string, fn func(context.Context) error) error {
	if tenantID == "" {
		return errors.New("tenant_id is required")
	}
	return u.WithinTx(ctx, fn)
}

type fakeGateway struct {
	calls            []providers.AuthorizeRequest
	results          []providers.OperationResult
	errs             []error
	captureCalls     []providers.CaptureRequest
	captureResults   []providers.OperationResult
	captureErrs      []error
	cancelCalls      []providers.CancelRequest
	cancelResults    []providers.OperationResult
	cancelErrs       []error
	refundCalls      []providers.RefundRequest
	refundResults    []providers.OperationResult
	refundErrs       []error
	statusCalls      []providers.StatusRequest
	statusResults    []providers.OperationResult
	statusErrs       []error
	statusHook       func()
	txOpen           *int
	txOpenDuringCall []int
}

func (g *fakeGateway) recordTx() {
	if g.txOpen != nil {
		g.txOpenDuringCall = append(g.txOpenDuringCall, *g.txOpen)
	}
}

func (g *fakeGateway) Authorize(_ context.Context, req providers.AuthorizeRequest) (providers.OperationResult, error) {
	idx := len(g.calls)
	g.calls = append(g.calls, req)
	g.recordTx()
	var result providers.OperationResult
	var err error
	if idx < len(g.results) {
		result = g.results[idx]
	}
	if idx < len(g.errs) {
		err = g.errs[idx]
	}
	return result, err
}

func (g *fakeGateway) Capture(_ context.Context, req providers.CaptureRequest) (providers.OperationResult, error) {
	idx := len(g.captureCalls)
	g.captureCalls = append(g.captureCalls, req)
	g.recordTx()
	var result providers.OperationResult
	var err error
	if idx < len(g.captureResults) {
		result = g.captureResults[idx]
	}
	if idx < len(g.captureErrs) {
		err = g.captureErrs[idx]
	}
	return result, err
}

func (g *fakeGateway) Cancel(_ context.Context, req providers.CancelRequest) (providers.OperationResult, error) {
	idx := len(g.cancelCalls)
	g.cancelCalls = append(g.cancelCalls, req)
	g.recordTx()
	var result providers.OperationResult
	var err error
	if idx < len(g.cancelResults) {
		result = g.cancelResults[idx]
	}
	if idx < len(g.cancelErrs) {
		err = g.cancelErrs[idx]
	}
	return result, err
}

func (g *fakeGateway) Refund(_ context.Context, req providers.RefundRequest) (providers.OperationResult, error) {
	idx := len(g.refundCalls)
	g.refundCalls = append(g.refundCalls, req)
	g.recordTx()
	var result providers.OperationResult
	var err error
	if idx < len(g.refundResults) {
		result = g.refundResults[idx]
	}
	if idx < len(g.refundErrs) {
		err = g.refundErrs[idx]
	}
	return result, err
}

func (g *fakeGateway) Capabilities(_ context.Context) (providers.Capabilities, error) {
	return providers.Capabilities{
		ProviderID:     "stub",
		Currencies:     []string{"EUR", "USD"},
		Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
		MinAmountMinor: 1,
		MaxAmountMinor: 1_000_000_000_000,
	}, nil
}

func (g *fakeGateway) GetStatus(_ context.Context, req providers.StatusRequest) (providers.OperationResult, error) {
	idx := len(g.statusCalls)
	g.statusCalls = append(g.statusCalls, req)
	g.recordTx()
	if g.statusHook != nil {
		hook := g.statusHook
		g.statusHook = nil
		hook()
	}
	var result providers.OperationResult
	var err error
	if idx < len(g.statusResults) {
		result = g.statusResults[idx]
	}
	if idx < len(g.statusErrs) {
		err = g.statusErrs[idx]
	}
	return result, err
}

type fakePresenter struct{}

func (fakePresenter) RiskDenied(p domain.PaymentIntent, r RiskAssessment) (StoredResponse, error) {
	return StoredResponse{Status: 422, ContentType: "application/problem+json", Body: []byte("risk-denied:" + r.Decision)}, nil
}

func (fakePresenter) RiskHeld(p domain.PaymentIntent, r RiskAssessment) (StoredResponse, error) {
	return StoredResponse{Status: 202, ContentType: "application/json", Body: []byte("risk-held:" + p.ID + ":" + r.Decision)}, nil
}

func (fakePresenter) Created(p domain.PaymentIntent) (StoredResponse, error) {
	return StoredResponse{
		Status:      201,
		ContentType: "application/json",
		Body:        []byte(fmt.Sprintf("created:%s:%d", p.ID, p.Version)),
	}, nil
}

func (fakePresenter) Authorized(p domain.PaymentIntent) (StoredResponse, error) {
	status := 200
	if p.Status == domain.PaymentUnknown || p.Status == domain.PaymentProcessing {
		status = 202
	}
	return StoredResponse{
		Status:      status,
		ContentType: "application/json",
		Body:        []byte(fmt.Sprintf("authorized:%s:%s:%d", p.ID, p.Status, p.Version)),
	}, nil
}

func (fakePresenter) Refunded(r domain.Refund) (StoredResponse, error) {
	status := 202
	if r.Status.IsFinal() {
		status = 201
	}
	return StoredResponse{
		Status:      status,
		ContentType: "application/json",
		Body:        []byte(fmt.Sprintf("refunded:%s:%s", r.ID, r.Status)),
	}, nil
}

type fakeIdempotencyStore struct {
	items  map[string]IdempotencyRecord
	onWait func()
}

func newFakeIdempotencyStore() *fakeIdempotencyStore {
	return &fakeIdempotencyStore{items: map[string]IdempotencyRecord{}}
}

func idempotencyStorageKey(tenantID, operation, key string) string {
	return tenantID + "|" + operation + "|" + key
}

func (s *fakeIdempotencyStore) Reserve(_ context.Context, rec IdempotencyRecord) (IdempotencyRecord, bool, error) {
	storageKey := idempotencyStorageKey(rec.TenantID, rec.Operation, rec.Key)
	if existing, ok := s.items[storageKey]; ok {
		return existing, false, nil
	}
	s.items[storageKey] = rec
	return rec, true, nil
}

func (s *fakeIdempotencyStore) Complete(_ context.Context, tenantID, operation, key string, resp StoredResponse) error {
	storageKey := idempotencyStorageKey(tenantID, operation, key)
	rec, ok := s.items[storageKey]
	if !ok {
		return ErrIdempotencyRecordNotFound
	}
	completedAt := fixedNow
	rec.State = IdempotencyCompleted
	rec.ResponseStatus = resp.Status
	rec.ResponseContentType = resp.ContentType
	rec.ResponseBody = append([]byte(nil), resp.Body...)
	rec.CompletedAt = &completedAt
	rec.OwnerID = ""
	rec.LeaseExpiresAt = nil
	s.items[storageKey] = rec
	return nil
}

func (s *fakeIdempotencyStore) Get(_ context.Context, tenantID, operation, key string) (IdempotencyRecord, error) {
	rec, ok := s.items[idempotencyStorageKey(tenantID, operation, key)]
	if !ok {
		return IdempotencyRecord{}, ErrIdempotencyRecordNotFound
	}
	return rec, nil
}

func (s *fakeIdempotencyStore) ClaimExpired(_ context.Context, now time.Time, ownerID string, leaseExpiresAt time.Time, limit int) ([]IdempotencyRecord, error) {
	var candidates []IdempotencyRecord
	for _, rec := range s.items {
		if rec.State != IdempotencyInProgress {
			continue
		}
		if rec.LeaseExpiresAt != nil && rec.LeaseExpiresAt.After(now) {
			continue
		}
		candidates = append(candidates, rec)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].Key < candidates[j].Key
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}
	out := make([]IdempotencyRecord, 0, len(candidates))
	for _, rec := range candidates {
		rec.OwnerID = ownerID
		lease := leaseExpiresAt
		rec.LeaseExpiresAt = &lease
		rec.Attempts++
		s.items[idempotencyStorageKey(rec.TenantID, rec.Operation, rec.Key)] = rec
		out = append(out, rec)
	}
	return out, nil
}

func (s *fakeIdempotencyStore) ClaimUnknown(_ context.Context, now time.Time, ownerID string, leaseExpiresAt time.Time, limit int) ([]IdempotencyRecord, error) {
	var candidates []IdempotencyRecord
	for _, rec := range s.items {
		if rec.State != IdempotencyCompleted || rec.Operation != OperationAuthorizePayment || rec.ResponseStatus != 202 {
			continue
		}
		if rec.LeaseExpiresAt != nil && rec.LeaseExpiresAt.After(now) {
			continue
		}
		candidates = append(candidates, rec)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].Key < candidates[j].Key
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}
	out := make([]IdempotencyRecord, 0, len(candidates))
	for _, rec := range candidates {
		rec.OwnerID = ownerID
		lease := leaseExpiresAt
		rec.LeaseExpiresAt = &lease
		rec.Attempts++
		s.items[idempotencyStorageKey(rec.TenantID, rec.Operation, rec.Key)] = rec
		out = append(out, rec)
	}
	return out, nil
}

func (s *fakeIdempotencyStore) Release(_ context.Context, tenantID, operation, key, ownerID string, leaseExpiresAt time.Time) error {
	storageKey := idempotencyStorageKey(tenantID, operation, key)
	rec, ok := s.items[storageKey]
	if !ok {
		return ErrIdempotencyRecordNotFound
	}
	if (rec.State != IdempotencyInProgress && rec.State != IdempotencyCompleted) || rec.OwnerID != ownerID {
		return nil
	}
	lease := leaseExpiresAt
	rec.OwnerID = ""
	rec.LeaseExpiresAt = &lease
	s.items[storageKey] = rec
	return nil
}

func (s *fakeIdempotencyStore) CountInProgress(_ context.Context) (int64, error) {
	var count int64
	for _, rec := range s.items {
		if rec.State == IdempotencyInProgress {
			count++
		}
	}
	return count, nil
}

func (s *fakeIdempotencyStore) WaitForCompletion(ctx context.Context, tenantID, operation, key string, _ time.Time) (IdempotencyRecord, error) {
	if s.onWait != nil {
		hook := s.onWait
		s.onWait = nil
		hook()
	}
	for i := 0; i < 5; i++ {
		rec, ok := s.items[idempotencyStorageKey(tenantID, operation, key)]
		if !ok {
			return IdempotencyRecord{}, ErrIdempotencyRecordNotFound
		}
		if rec.State == IdempotencyCompleted {
			return rec, nil
		}
		select {
		case <-ctx.Done():
			return IdempotencyRecord{}, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	rec := s.items[idempotencyStorageKey(tenantID, operation, key)]
	return rec, nil
}

type fakeProviderOperations struct {
	items map[string]ProviderOperation
}

func newFakeProviderOperations() *fakeProviderOperations {
	return &fakeProviderOperations{items: map[string]ProviderOperation{}}
}

func providerOpKey(tenantID, attemptID string) string { return tenantID + "/" + attemptID }

func (r *fakeProviderOperations) Create(_ context.Context, op ProviderOperation) error {
	key := providerOpKey(op.TenantID, op.AttemptID)
	if _, ok := r.items[key]; ok {
		return fmt.Errorf("duplicate provider operation %s", op.AttemptID)
	}
	r.items[key] = op
	return nil
}

func (r *fakeProviderOperations) FinishByAttempt(_ context.Context, tenantID, attemptID string, state ProviderOperationState, providerReference, errorClass string, finishedAt time.Time) error {
	key := providerOpKey(tenantID, attemptID)
	op, ok := r.items[key]
	if !ok {
		return nil
	}
	if op.State != ProviderOperationPending && op.State != ProviderOperationUnknown {
		return nil
	}
	op.State = state
	op.ProviderReference = providerReference
	op.ErrorClass = errorClass
	finished := finishedAt
	op.FinishedAt = &finished
	r.items[key] = op
	return nil
}

func (r *fakeProviderOperations) GetByAttempt(_ context.Context, tenantID, attemptID string) (ProviderOperation, error) {
	op, ok := r.items[providerOpKey(tenantID, attemptID)]
	if !ok {
		return ProviderOperation{}, ErrProviderOperationNotFound
	}
	return op, nil
}

func (r *fakeProviderOperations) ListByPayment(_ context.Context, tenantID, paymentID string) ([]ProviderOperation, error) {
	out := make([]ProviderOperation, 0)
	for _, op := range r.items {
		if op.TenantID == tenantID && op.PaymentID == paymentID {
			out = append(out, op)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

type fakeLedgerPoster struct {
	calls       []ledgerapplication.RecordCaptureCommand
	refundCalls []ledgerapplication.RecordRefundCommand
	err         error
}

func (p *fakeLedgerPoster) RecordCapture(_ context.Context, cmd ledgerapplication.RecordCaptureCommand) (ledgerdomain.JournalEntry, error) {
	p.calls = append(p.calls, cmd)
	if p.err != nil {
		return ledgerdomain.JournalEntry{}, p.err
	}
	return ledgerdomain.JournalEntry{
		ID:         "lje_fake",
		TenantID:   cmd.TenantID,
		PaymentID:  cmd.PaymentID,
		SourceType: ledgerdomain.SourceCapture,
		SourceID:   cmd.CaptureOperationID,
	}, nil
}

func (p *fakeLedgerPoster) PostedCaptureFee(_ context.Context, tenantID, paymentID, currency string) (ledgerdomain.Money, error) {
	for i := len(p.calls) - 1; i >= 0; i-- {
		call := p.calls[i]
		if call.TenantID == tenantID && call.PaymentID == paymentID && call.Fee.Currency == currency {
			return call.Fee, nil
		}
	}
	return ledgerdomain.Money{}, ledgerapplication.ErrEntryNotFound
}

func (p *fakeLedgerPoster) RecordRefund(_ context.Context, cmd ledgerapplication.RecordRefundCommand) (ledgerdomain.JournalEntry, error) {
	p.refundCalls = append(p.refundCalls, cmd)
	if p.err != nil {
		return ledgerdomain.JournalEntry{}, p.err
	}
	return ledgerdomain.JournalEntry{
		ID:         "lje_refund_fake",
		TenantID:   cmd.TenantID,
		PaymentID:  cmd.PaymentID,
		SourceType: ledgerdomain.SourceRefund,
		SourceID:   cmd.RefundID,
	}, nil
}

type fakeFeeSchedule struct {
	bps        int64
	fixedMinor int64
	err        error
}

func (f *fakeFeeSchedule) CaptureFee(_ context.Context, _, _ string, amount ledgerdomain.Money) (ledgerdomain.Money, error) {
	if f.err != nil {
		return ledgerdomain.Money{}, f.err
	}
	return ledgerdomain.Money{
		MinorUnits: amount.MinorUnits*f.bps/10000 + f.fixedMinor,
		Currency:   amount.Currency,
	}, nil
}

type harness struct {
	service     *PaymentService
	payments    *fakePayments
	attempts    *fakeAttempts
	history     *fakeHistory
	merchants   *fakeMerchants
	uow         *fakeUnitOfWork
	clock       *fakeClock
	ids         *seqIDs
	gateway     *fakeGateway
	idempotency *fakeIdempotencyStore
	providerOps *fakeProviderOperations
	refunds     *fakeRefunds
	events      *fakeEventPublisher
	ledger      *fakeLedgerPoster
	fees        *fakeFeeSchedule
	keySeq      int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	uow := &fakeUnitOfWork{}
	gateway := &fakeGateway{txOpen: &uow.open}
	h := &harness{
		payments:    newFakePayments(),
		attempts:    newFakeAttempts(),
		history:     &fakeHistory{},
		merchants:   &fakeMerchants{exists: map[string]bool{"ten_1/mer_1": true, "ten_2/mer_2": true}},
		uow:         uow,
		clock:       &fakeClock{now: fixedNow},
		ids:         &seqIDs{},
		gateway:     gateway,
		idempotency: newFakeIdempotencyStore(),
		providerOps: newFakeProviderOperations(),
		refunds:     newFakeRefunds(),
		events:      &fakeEventPublisher{},
		ledger:      &fakeLedgerPoster{},
		fees:        &fakeFeeSchedule{bps: 300},
	}
	service, err := NewPaymentService(Dependencies{
		Payments:               h.payments,
		Attempts:               h.attempts,
		History:                h.history,
		Merchants:              h.merchants,
		UnitOfWork:             h.uow,
		Clock:                  h.clock,
		IDs:                    h.ids,
		Gateway:                gateway,
		DefaultProviderID:      "stub",
		Idempotency:            h.idempotency,
		ProviderOperations:     h.providerOps,
		Refunds:                h.refunds,
		Events:                 h.events,
		Presenter:              fakePresenter{},
		Ledger:                 h.ledger,
		Fees:                   h.fees,
		IdempotencyWaitTimeout: 5 * time.Second,
		IdempotencyLease:       time.Minute,
	})
	if err != nil {
		t.Fatalf("NewPaymentService() unexpected error = %v", err)
	}
	h.service = service
	return h
}

func (h *harness) nextKey() string {
	h.keySeq++
	return fmt.Sprintf("key-%d", h.keySeq)
}

func (h *harness) createPayment(t *testing.T) domain.PaymentIntent {
	t.Helper()
	amount, err := domain.NewMoney(100000, "EUR")
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	result, err := h.service.CreatePayment(context.Background(), CreatePaymentCommand{
		TenantID:       "ten_1",
		MerchantID:     "mer_1",
		Reference:      "order-1",
		Amount:         amount,
		IdempotencyKey: h.nextKey(),
	})
	if err != nil {
		t.Fatalf("CreatePayment() unexpected error = %v", err)
	}
	return result.Payment
}

func TestCreatePayment(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)

	if p.Status != domain.PaymentCreated || p.Version != 1 {
		t.Fatalf("status/version = %s/%d, want CREATED/1", p.Status, p.Version)
	}
	if p.ID != "pay_1" || p.TenantID != "ten_1" || p.MerchantID != "mer_1" {
		t.Fatalf("payment identity = %+v", p)
	}
	if p.Amount.MinorUnits != 100000 || p.Amount.Currency != "EUR" {
		t.Fatalf("amount = %+v", p.Amount)
	}
	if len(h.history.transitions) != 1 {
		t.Fatalf("history transitions = %d, want 1", len(h.history.transitions))
	}
	tr := h.history.transitions[0]
	if tr.To != domain.PaymentCreated || tr.Reason != "payment_created" || tr.PaymentID != p.ID {
		t.Fatalf("transition = %+v", tr)
	}
}

func TestCreatePaymentRejectsUnknownMerchant(t *testing.T) {
	h := newHarness(t)
	amount, _ := domain.NewMoney(100000, "EUR")
	_, err := h.service.CreatePayment(context.Background(), CreatePaymentCommand{
		TenantID:       "ten_1",
		MerchantID:     "mer_other",
		Amount:         amount,
		IdempotencyKey: "merchant-missing",
	})
	if !errors.Is(err, ErrMerchantNotFound) {
		t.Fatalf("error = %v, want %v", err, ErrMerchantNotFound)
	}
	if len(h.payments.items) != 0 {
		t.Fatalf("payments persisted = %d, want 0", len(h.payments.items))
	}
}

func TestCreatePaymentRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name    string
		cmd     CreatePaymentCommand
		wantErr error
	}{
		{
			name:    "missing tenant",
			cmd:     CreatePaymentCommand{MerchantID: "mer_1", Amount: domain.Money{MinorUnits: 100, Currency: "EUR"}, IdempotencyKey: "invalid-1"},
			wantErr: domain.ErrInvalidArgument,
		},
		{
			name:    "missing merchant",
			cmd:     CreatePaymentCommand{TenantID: "ten_1", Amount: domain.Money{MinorUnits: 100, Currency: "EUR"}, IdempotencyKey: "invalid-2"},
			wantErr: domain.ErrInvalidArgument,
		},
		{
			name:    "zero amount",
			cmd:     CreatePaymentCommand{TenantID: "ten_1", MerchantID: "mer_1", Amount: domain.Money{MinorUnits: 0, Currency: "EUR"}, IdempotencyKey: "invalid-3"},
			wantErr: domain.ErrInvalidAmount,
		},
		{
			name:    "unsupported currency",
			cmd:     CreatePaymentCommand{TenantID: "ten_1", MerchantID: "mer_1", Amount: domain.Money{MinorUnits: 100, Currency: "XYZ"}, IdempotencyKey: "invalid-4"},
			wantErr: domain.ErrUnsupportedCurrency,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			_, err := h.service.CreatePayment(context.Background(), tt.cmd)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestAuthorizePaymentSuccess(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	h.gateway.results = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "provider_ref_1",
	}}

	authorizeResult, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: "auth-key"})
	if err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}
	got := authorizeResult.Payment
	if got.Status != domain.PaymentAuthorized || got.Version != 3 {
		t.Fatalf("status/version = %s/%d, want AUTHORIZED/3", got.Status, got.Version)
	}

	if len(h.gateway.calls) != 1 {
		t.Fatalf("gateway calls = %d, want 1", len(h.gateway.calls))
	}
	call := h.gateway.calls[0]
	if call.ProviderID != "stub" || call.PaymentID != p.ID || call.Reference != "order-1" {
		t.Fatalf("gateway request = %+v", call)
	}
	if call.Amount.MinorUnits != 100000 || call.Amount.Currency != "EUR" {
		t.Fatalf("gateway amount = %+v", call.Amount)
	}
	if call.IdempotencyKey == "" {
		t.Fatal("gateway idempotency key is empty")
	}
	if len(h.gateway.txOpenDuringCall) != 1 || h.gateway.txOpenDuringCall[0] != 0 {
		t.Fatalf("provider call happened inside a transaction: %v", h.gateway.txOpenDuringCall)
	}
	if h.uow.maxOpen != 1 {
		t.Fatalf("max open transactions = %d, want 1", h.uow.maxOpen)
	}

	attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", call.IdempotencyKey)
	if err != nil {
		t.Fatalf("attempt lookup error = %v", err)
	}
	if attempt.Status != domain.AttemptSucceeded || attempt.ProviderReference != "provider_ref_1" {
		t.Fatalf("attempt = %+v", attempt)
	}

	if len(h.history.transitions) != 3 {
		t.Fatalf("history transitions = %d, want 3", len(h.history.transitions))
	}
	if h.history.transitions[1].Reason != "authorization_started" || h.history.transitions[2].Reason != "authorization_succeeded" {
		t.Fatalf("history reasons = %q, %q", h.history.transitions[1].Reason, h.history.transitions[2].Reason)
	}
}

func TestAuthorizePaymentOutcomes(t *testing.T) {
	tests := []struct {
		name              string
		result            providers.OperationResult
		err               error
		wantStatus        domain.PaymentStatus
		wantAttemptStatus domain.AttemptStatus
		wantFailureClass  domain.FailureClass
	}{
		{
			name:              "declined",
			result:            providers.OperationResult{Status: providers.StatusFailed, FailureClass: providers.FailureDeclined},
			wantStatus:        domain.PaymentFailed,
			wantAttemptStatus: domain.AttemptFailed,
			wantFailureClass:  domain.FailureDeclined,
		},
		{
			name:              "unknown result",
			result:            providers.OperationResult{Status: providers.StatusUnknown, FailureClass: providers.FailureUnknownOutcome},
			wantStatus:        domain.PaymentUnknown,
			wantAttemptStatus: domain.AttemptUnknown,
			wantFailureClass:  domain.FailureUnknownOutcome,
		},
		{
			name:              "unknown error class",
			err:               &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "TIMEOUT", Message: "timeout after send"},
			wantStatus:        domain.PaymentUnknown,
			wantAttemptStatus: domain.AttemptUnknown,
			wantFailureClass:  domain.FailureUnknownOutcome,
		},
		{
			name:              "no effect error",
			err:               &providers.Error{Class: providers.ErrorClassNoEffect, Code: "CONNECTION_REFUSED", Message: "provider unavailable"},
			wantStatus:        domain.PaymentFailed,
			wantAttemptStatus: domain.AttemptFailed,
			wantFailureClass:  domain.FailureUnavailable,
		},
		{
			name:              "definitive failure error",
			err:               &providers.Error{Class: providers.ErrorClassDefinitiveFailure, Code: "REJECTED", Message: "provider rejected"},
			wantStatus:        domain.PaymentFailed,
			wantAttemptStatus: domain.AttemptFailed,
			wantFailureClass:  domain.FailureDeclined,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			p := h.createPayment(t)
			h.gateway.results = []providers.OperationResult{tt.result}
			h.gateway.errs = []error{tt.err}

			authorizeResult, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()})
			if err != nil {
				t.Fatalf("AuthorizePayment() unexpected error = %v", err)
			}
			got := authorizeResult.Payment
			if got.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s", got.Status, tt.wantStatus)
			}
			attempt, err := h.attempts.GetForUpdate(context.Background(), "ten_1", h.gateway.calls[0].IdempotencyKey)
			if err != nil {
				t.Fatalf("attempt lookup error = %v", err)
			}
			if attempt.Status != tt.wantAttemptStatus || attempt.FailureClass != tt.wantFailureClass {
				t.Fatalf("attempt = %+v, want status %s and failure class %s", attempt, tt.wantAttemptStatus, tt.wantFailureClass)
			}
		})
	}
}

func TestAuthorizePaymentRejectsInvalidState(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	h.gateway.results = []providers.OperationResult{{Status: providers.StatusSucceeded, ProviderReference: "ref_1"}}
	if _, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()}); err != nil {
		t.Fatalf("first AuthorizePayment() unexpected error = %v", err)
	}

	_, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()})
	if !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("second AuthorizePayment() error = %v, want %v", err, domain.ErrInvalidTransition)
	}
	if len(h.gateway.calls) != 1 {
		t.Fatalf("gateway calls = %d, want 1", len(h.gateway.calls))
	}
}

func TestAuthorizePaymentNotFound(t *testing.T) {
	h := newHarness(t)
	_, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: "pay_missing", IdempotencyKey: h.nextKey()})
	if !errors.Is(err, ErrPaymentNotFound) {
		t.Fatalf("error = %v, want %v", err, ErrPaymentNotFound)
	}
	if len(h.gateway.calls) != 0 {
		t.Fatalf("gateway calls = %d, want 0", len(h.gateway.calls))
	}
}

func TestGetPayment(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)

	got, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil || got.ID != p.ID {
		t.Fatalf("GetPayment() = %+v, %v", got, err)
	}
	if _, err := h.service.GetPayment(context.Background(), "ten_1", "pay_missing"); !errors.Is(err, ErrPaymentNotFound) {
		t.Fatalf("GetPayment() missing error = %v, want %v", err, ErrPaymentNotFound)
	}
}

func TestListAttemptsPagination(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	h.gateway.results = []providers.OperationResult{{Status: providers.StatusSucceeded, ProviderReference: "ref_1"}}
	if _, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()}); err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}

	for i, offset := range []time.Duration{2 * time.Second, 3 * time.Second} {
		attempt, err := domain.NewPaymentAttempt(fmt.Sprintf("att_extra_%d", i), "ten_1", p.ID, "stub", domain.OperationAuthorize, fixedNow.Add(offset))
		if err != nil {
			t.Fatalf("NewPaymentAttempt() unexpected error = %v", err)
		}
		if err := h.attempts.Create(context.Background(), attempt); err != nil {
			t.Fatalf("attempt Create() unexpected error = %v", err)
		}
	}

	var seen []string
	cursor := ""
	for page := 0; page < 3; page++ {
		got, err := h.service.ListAttempts(context.Background(), ListAttemptsQuery{TenantID: "ten_1", PaymentID: p.ID, Cursor: cursor, Limit: 1})
		if err != nil {
			t.Fatalf("ListAttempts() page %d unexpected error = %v", page, err)
		}
		if len(got.Data) != 1 {
			t.Fatalf("ListAttempts() page %d len = %d, want 1", page, len(got.Data))
		}
		seen = append(seen, got.Data[0].ID)
		cursor = got.NextCursor
		if page < 2 && cursor == "" {
			t.Fatalf("ListAttempts() page %d missing next cursor", page)
		}
		if page == 2 && cursor != "" {
			t.Fatalf("ListAttempts() last page returned cursor %q", cursor)
		}
	}
	want := []string{"att_3", "att_extra_0", "att_extra_1"}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("attempts order = %v, want %v", seen, want)
		}
	}

	if _, err := h.service.ListAttempts(context.Background(), ListAttemptsQuery{TenantID: "ten_1", PaymentID: p.ID, Cursor: "not-a-cursor"}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("invalid cursor error = %v, want %v", err, ErrInvalidCursor)
	}
	if _, err := h.service.ListAttempts(context.Background(), ListAttemptsQuery{TenantID: "ten_1", PaymentID: "pay_missing"}); !errors.Is(err, ErrPaymentNotFound) {
		t.Fatalf("missing payment error = %v, want %v", err, ErrPaymentNotFound)
	}
	all, err := h.service.ListAttempts(context.Background(), ListAttemptsQuery{TenantID: "ten_1", PaymentID: p.ID, Limit: 500})
	if err != nil || len(all.Data) != 3 || all.NextCursor != "" {
		t.Fatalf("ListAttempts() clamped = %d items, cursor %q, err %v", len(all.Data), all.NextCursor, err)
	}
}
