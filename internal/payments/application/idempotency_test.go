package application

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

func TestCanonicalPayloadHash(t *testing.T) {
	t.Run("key order does not change the hash", func(t *testing.T) {
		first, err := CanonicalPayloadHash(map[string]any{
			"b":      2,
			"a":      1,
			"nested": map[string]any{"z": true, "a": "x"},
		})
		if err != nil {
			t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
		}
		second, err := CanonicalPayloadHash(map[string]any{
			"nested": map[string]any{"a": "x", "z": true},
			"a":      1,
			"b":      2,
		})
		if err != nil {
			t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
		}
		if first != second {
			t.Fatal("equivalent payloads produced different hashes")
		}
	})

	t.Run("struct and equivalent map produce the same hash", func(t *testing.T) {
		type payload struct {
			B int    `json:"b"`
			A string `json:"a"`
		}
		fromStruct, err := CanonicalPayloadHash(payload{B: 2, A: "x"})
		if err != nil {
			t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
		}
		fromMap, err := CanonicalPayloadHash(map[string]any{"a": "x", "b": 2})
		if err != nil {
			t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
		}
		if fromStruct != fromMap {
			t.Fatal("struct and equivalent map produced different hashes")
		}
	})

	t.Run("different payloads produce different hashes", func(t *testing.T) {
		first, _ := CanonicalPayloadHash(map[string]any{"amount": 100000})
		second, _ := CanonicalPayloadHash(map[string]any{"amount": 100001})
		if first == second {
			t.Fatal("different payloads produced the same hash")
		}
	})

	t.Run("large integers are preserved exactly", func(t *testing.T) {
		first, err := CanonicalPayloadHash(map[string]any{"n": int64(9007199254740993)})
		if err != nil {
			t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
		}
		second, err := CanonicalPayloadHash(map[string]any{"n": int64(9007199254740992)})
		if err != nil {
			t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
		}
		if first == second {
			t.Fatal("integers above 2^53 collided; numbers must not be converted to float64")
		}
	})

	t.Run("typed payload fast paths match generic canonical encoding", func(t *testing.T) {
		money := canonicalMoneyPayload{Currency: "EUR", MinorUnits: 9007199254740993}
		cases := []struct {
			name    string
			typed   any
			generic any
		}{
			{
				name: "create payment",
				typed: createPaymentPayload{
					MerchantID: "mer_<&>",
					Amount:     moneyPayload{MinorUnits: money.MinorUnits, Currency: money.Currency},
					Reference:  "order-\"quoted\"-<&>",
				},
				generic: map[string]any{
					"merchant_id": "mer_<&>",
					"amount":      map[string]any{"minor_units": money.MinorUnits, "currency": money.Currency},
					"reference":   "order-\"quoted\"-<&>",
				},
			},
			{
				name: "refund",
				typed: refundPayload{
					PaymentID: "pay_<&>",
					Amount:    moneyPayload{MinorUnits: money.MinorUnits, Currency: money.Currency},
					Reason:    "reason-\"quoted\"-<&>",
				},
				generic: map[string]any{
					"payment_id": "pay_<&>",
					"amount":     map[string]any{"minor_units": money.MinorUnits, "currency": money.Currency},
					"reason":     "reason-\"quoted\"-<&>",
				},
			},
			{
				name:    "authorize",
				typed:   authorizePayload{PaymentID: "pay_<&>"},
				generic: map[string]any{"payment_id": "pay_<&>"},
			},
		}
		for _, tc := range cases {
			typedHash, err := CanonicalPayloadHash(tc.typed)
			if err != nil {
				t.Fatalf("%s typed hash error = %v", tc.name, err)
			}
			genericHash, err := CanonicalPayloadHash(tc.generic)
			if err != nil {
				t.Fatalf("%s generic hash error = %v", tc.name, err)
			}
			if typedHash != genericHash {
				t.Fatalf("%s fast path hash differs from generic canonical encoding", tc.name)
			}
		}
	})
}

func testCreateCommand(t *testing.T, key string) CreatePaymentCommand {
	t.Helper()
	amount, err := domain.NewMoney(100000, "EUR")
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	return CreatePaymentCommand{
		TenantID:       "ten_1",
		MerchantID:     "mer_1",
		Reference:      "order-1",
		Amount:         amount,
		IdempotencyKey: key,
	}
}

func TestCreatePaymentReplayReturnsStoredResponse(t *testing.T) {
	h := newHarness(t)
	cmd := testCreateCommand(t, "create-key")

	first, err := h.service.CreatePayment(context.Background(), cmd)
	if err != nil {
		t.Fatalf("first CreatePayment() unexpected error = %v", err)
	}
	if first.Payment.ID == "" || first.Replay != nil || first.InProgress {
		t.Fatalf("first result = %+v", first)
	}
	if len(h.payments.items) != 1 {
		t.Fatalf("payments persisted = %d, want 1", len(h.payments.items))
	}

	second, err := h.service.CreatePayment(context.Background(), cmd)
	if err != nil {
		t.Fatalf("second CreatePayment() unexpected error = %v", err)
	}
	if second.Replay == nil {
		t.Fatalf("second result has no replay: %+v", second)
	}
	wantBody := []byte(fmt.Sprintf("created:%s:1", first.Payment.ID))
	if second.Replay.Status != 201 || second.Replay.ContentType != "application/json" || !bytes.Equal(second.Replay.Body, wantBody) {
		t.Fatalf("replayed response = %+v, want 201 with body %q", second.Replay, wantBody)
	}
	if len(h.payments.items) != 1 || len(h.history.transitions) != 1 {
		t.Fatalf("replay changed state: payments=%d history=%d", len(h.payments.items), len(h.history.transitions))
	}
}

func TestCreatePaymentPayloadConflict(t *testing.T) {
	h := newHarness(t)
	cmd := testCreateCommand(t, "create-key")
	if _, err := h.service.CreatePayment(context.Background(), cmd); err != nil {
		t.Fatalf("first CreatePayment() unexpected error = %v", err)
	}

	differentAmount := cmd
	otherAmount, err := domain.NewMoney(200000, "EUR")
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	differentAmount.Amount = otherAmount
	if _, err := h.service.CreatePayment(context.Background(), differentAmount); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("different amount error = %v, want %v", err, ErrIdempotencyConflict)
	}

	differentReference := cmd
	differentReference.Reference = "order-2"
	if _, err := h.service.CreatePayment(context.Background(), differentReference); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("different reference error = %v, want %v", err, ErrIdempotencyConflict)
	}
	if len(h.payments.items) != 1 {
		t.Fatalf("payments persisted = %d, want 1", len(h.payments.items))
	}

	replay, err := h.service.CreatePayment(context.Background(), cmd)
	if err != nil || replay.Replay == nil {
		t.Fatalf("replay after conflicts = %+v, %v", replay, err)
	}
}

func TestCreatePaymentIdempotencyKeyValidation(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		wantErr error
	}{
		{name: "empty key", key: "", wantErr: ErrIdempotencyKeyRequired},
		{name: "key too long", key: strings.Repeat("k", 256), wantErr: ErrInvalidIdempotencyKey},
		{name: "key with space", key: "key with space", wantErr: ErrInvalidIdempotencyKey},
		{name: "key with control character", key: "key\twith\ttabs", wantErr: ErrInvalidIdempotencyKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			_, err := h.service.CreatePayment(context.Background(), testCreateCommand(t, tt.key))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("CreatePayment() error = %v, want %v", err, tt.wantErr)
			}
			if len(h.payments.items) != 0 || len(h.idempotency.items) != 0 {
				t.Fatalf("invalid key persisted state: payments=%d idempotency=%d", len(h.payments.items), len(h.idempotency.items))
			}
		})
	}

	t.Run("maximum valid length", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.service.CreatePayment(context.Background(), testCreateCommand(t, strings.Repeat("k", 255))); err != nil {
			t.Fatalf("CreatePayment() with 255-char key unexpected error = %v", err)
		}
	})
}

func TestCreatePaymentSameKeyDifferentTenants(t *testing.T) {
	h := newHarness(t)
	amount, err := domain.NewMoney(100000, "EUR")
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	cmdA := CreatePaymentCommand{TenantID: "ten_1", MerchantID: "mer_1", Reference: "order-1", Amount: amount, IdempotencyKey: "shared-key"}
	cmdB := CreatePaymentCommand{TenantID: "ten_2", MerchantID: "mer_2", Reference: "order-1", Amount: amount, IdempotencyKey: "shared-key"}

	resA, err := h.service.CreatePayment(context.Background(), cmdA)
	if err != nil {
		t.Fatalf("tenant A CreatePayment() unexpected error = %v", err)
	}
	resB, err := h.service.CreatePayment(context.Background(), cmdB)
	if err != nil {
		t.Fatalf("tenant B CreatePayment() unexpected error = %v", err)
	}
	if resA.Replay != nil || resB.Replay != nil {
		t.Fatalf("cross-tenant replay: A=%+v B=%+v", resA.Replay, resB.Replay)
	}
	if resA.Payment.ID == resB.Payment.ID || resA.Payment.TenantID != "ten_1" || resB.Payment.TenantID != "ten_2" {
		t.Fatalf("tenant payments = %+v / %+v", resA.Payment, resB.Payment)
	}
	if len(h.payments.items) != 2 {
		t.Fatalf("payments persisted = %d, want 2", len(h.payments.items))
	}

	replayA, err := h.service.CreatePayment(context.Background(), cmdA)
	if err != nil || replayA.Replay == nil || !bytes.Equal(replayA.Replay.Body, []byte(fmt.Sprintf("created:%s:1", resA.Payment.ID))) {
		t.Fatalf("tenant A replay = %+v, %v", replayA, err)
	}
}

func TestAuthorizePaymentReplay(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	h.gateway.results = []providers.OperationResult{authorizeSuccess}
	cmd := AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: "auth-key"}

	first, err := h.service.AuthorizePayment(context.Background(), cmd)
	if err != nil {
		t.Fatalf("first AuthorizePayment() unexpected error = %v", err)
	}
	if first.Payment.Status != domain.PaymentAuthorized || first.Replay != nil {
		t.Fatalf("first result = %+v", first)
	}

	second, err := h.service.AuthorizePayment(context.Background(), cmd)
	if err != nil {
		t.Fatalf("second AuthorizePayment() unexpected error = %v", err)
	}
	if second.Replay == nil {
		t.Fatalf("second result has no replay: %+v", second)
	}
	wantBody := []byte(fmt.Sprintf("authorized:%s:AUTHORIZED:3", p.ID))
	if second.Replay.Status != 200 || second.Replay.ContentType != "application/json" || !bytes.Equal(second.Replay.Body, wantBody) {
		t.Fatalf("replayed response = %+v, want 200 with body %q", second.Replay, wantBody)
	}
	if len(h.gateway.calls) != 1 || len(h.attempts.items) != 1 {
		t.Fatalf("replay changed state: gateway=%d attempts=%d", len(h.gateway.calls), len(h.attempts.items))
	}
}

func TestAuthorizePaymentPayloadConflict(t *testing.T) {
	h := newHarness(t)
	p1 := h.createPayment(t)
	p2 := h.createPayment(t)
	h.gateway.results = []providers.OperationResult{authorizeSuccess}

	if _, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p1.ID, IdempotencyKey: "auth-key"}); err != nil {
		t.Fatalf("first AuthorizePayment() unexpected error = %v", err)
	}

	_, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p2.ID, IdempotencyKey: "auth-key"})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("authorize with same key on another payment error = %v, want %v", err, ErrIdempotencyConflict)
	}
	p2Current, err := h.service.GetPayment(context.Background(), "ten_1", p2.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if p2Current.Status != domain.PaymentCreated {
		t.Fatalf("second payment status = %s, want CREATED", p2Current.Status)
	}
	if len(h.gateway.calls) != 1 || len(h.attempts.items) != 1 {
		t.Fatalf("conflict changed state: gateway=%d attempts=%d", len(h.gateway.calls), len(h.attempts.items))
	}
}

func TestAuthorizePaymentInProgressReplaysWhenCompleted(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	hash, err := CanonicalPayloadHash(authorizePayload{PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
	}
	storageKey := idempotencyStorageKey("ten_1", OperationAuthorizePayment, "inflight-key")
	h.idempotency.items[storageKey] = IdempotencyRecord{
		TenantID:    "ten_1",
		Operation:   OperationAuthorizePayment,
		Key:         "inflight-key",
		RequestHash: hash,
		State:       IdempotencyInProgress,
		ResourceID:  p.ID,
		CreatedAt:   fixedNow,
		ExpiresAt:   fixedNow.Add(time.Hour),
	}

	storedBody := []byte("stored-by-other-request")
	h.idempotency.onWait = func() {
		rec := h.idempotency.items[storageKey]
		completedAt := fixedNow
		rec.State = IdempotencyCompleted
		rec.ResponseStatus = 200
		rec.ResponseContentType = "application/json"
		rec.ResponseBody = storedBody
		rec.CompletedAt = &completedAt
		h.idempotency.items[storageKey] = rec
	}

	result, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: "inflight-key"})
	if err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}
	if result.Replay == nil || result.Replay.Status != 200 || !bytes.Equal(result.Replay.Body, storedBody) {
		t.Fatalf("result = %+v, want replayed stored response", result)
	}
	if len(h.gateway.calls) != 0 || len(h.attempts.items) != 0 {
		t.Fatalf("in-progress duplicate executed the operation: gateway=%d attempts=%d", len(h.gateway.calls), len(h.attempts.items))
	}
}

func TestAuthorizePaymentInProgressTimesOut(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	hash, err := CanonicalPayloadHash(authorizePayload{PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CanonicalPayloadHash() unexpected error = %v", err)
	}
	storageKey := idempotencyStorageKey("ten_1", OperationAuthorizePayment, "inflight-key")
	h.idempotency.items[storageKey] = IdempotencyRecord{
		TenantID:    "ten_1",
		Operation:   OperationAuthorizePayment,
		Key:         "inflight-key",
		RequestHash: hash,
		State:       IdempotencyInProgress,
		ResourceID:  p.ID,
		CreatedAt:   fixedNow,
		ExpiresAt:   fixedNow.Add(time.Hour),
	}

	result, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: "inflight-key"})
	if err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}
	if !result.InProgress || result.ResourceID != p.ID || result.Replay != nil {
		t.Fatalf("result = %+v, want InProgress for payment %s", result, p.ID)
	}
	if len(h.gateway.calls) != 0 || len(h.attempts.items) != 0 {
		t.Fatalf("in-progress duplicate executed the operation: gateway=%d attempts=%d", len(h.gateway.calls), len(h.attempts.items))
	}
	if rec := h.idempotency.items[storageKey]; rec.State != IdempotencyInProgress {
		t.Fatalf("record state = %s, want IN_PROGRESS", rec.State)
	}
}

func TestAuthorizePaymentMissingKey(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)

	_, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if !errors.Is(err, ErrIdempotencyKeyRequired) {
		t.Fatalf("AuthorizePayment() error = %v, want %v", err, ErrIdempotencyKeyRequired)
	}
	if len(h.gateway.calls) != 0 || len(h.attempts.items) != 0 {
		t.Fatalf("missing key executed the operation: gateway=%d attempts=%d", len(h.gateway.calls), len(h.attempts.items))
	}
}

func TestSameKeyDifferentOperationsDoNotInterfere(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	h.gateway.results = []providers.OperationResult{authorizeSuccess}

	result, err := h.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: p.ID, IdempotencyKey: h.nextKey()})
	if err != nil {
		t.Fatalf("AuthorizePayment() unexpected error = %v", err)
	}
	if result.Payment.Status != domain.PaymentAuthorized {
		t.Fatalf("status = %s, want AUTHORIZED", result.Payment.Status)
	}

	// A create key and an authorize key with the same literal value are scoped
	// by operation and must not collide.
	h2 := newHarness(t)
	createCmd := testCreateCommand(t, "same-literal")
	if _, err := h2.service.CreatePayment(context.Background(), createCmd); err != nil {
		t.Fatalf("CreatePayment() unexpected error = %v", err)
	}
	created := h2.createPayment(t)
	h2.gateway.results = []providers.OperationResult{authorizeSuccess}
	if _, err := h2.service.AuthorizePayment(context.Background(), AuthorizePaymentCommand{TenantID: "ten_1", PaymentID: created.ID, IdempotencyKey: "same-literal"}); err != nil {
		t.Fatalf("AuthorizePayment() with literal key used by create unexpected error = %v", err)
	}
}
