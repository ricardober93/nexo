package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

type fakeAPIKeyStore struct {
	keys     map[string]identitydomain.APIKey
	hashes   map[string][]byte
	lastUsed map[string]time.Time
}

func newFakeAPIKeyStore() *fakeAPIKeyStore {
	return &fakeAPIKeyStore{
		keys:     map[string]identitydomain.APIKey{},
		hashes:   map[string][]byte{},
		lastUsed: map[string]time.Time{},
	}
}

func (s *fakeAPIKeyStore) CreateAPIKey(_ context.Context, key identitydomain.APIKey, secretHash []byte) error {
	if _, exists := s.keys[key.ID]; exists {
		return errors.New("duplicate key")
	}
	s.keys[key.ID] = key
	s.hashes[key.ID] = append([]byte(nil), secretHash...)
	return nil
}

func (s *fakeAPIKeyStore) GetAPIKeyByID(_ context.Context, keyID string) (identitydomain.APIKey, []byte, error) {
	key, ok := s.keys[keyID]
	if !ok {
		return identitydomain.APIKey{}, nil, ErrAPIKeyNotFound
	}
	return key, append([]byte(nil), s.hashes[keyID]...), nil
}

func (s *fakeAPIKeyStore) GetAPIKey(_ context.Context, tenantID, keyID string) (identitydomain.APIKey, error) {
	key, ok := s.keys[keyID]
	if !ok || key.TenantID != tenantID {
		return identitydomain.APIKey{}, ErrAPIKeyNotFound
	}
	return key, nil
}

func (s *fakeAPIKeyStore) RevokeAPIKey(_ context.Context, tenantID, keyID string, revokedAt time.Time) (bool, error) {
	key, ok := s.keys[keyID]
	if !ok || key.TenantID != tenantID || key.RevokedAt != nil {
		return false, nil
	}
	key.RevokedAt = &revokedAt
	s.keys[keyID] = key
	return true, nil
}

func (s *fakeAPIKeyStore) UpdateLastUsed(_ context.Context, tenantID, keyID string, usedAt time.Time) error {
	key, ok := s.keys[keyID]
	if !ok || key.TenantID != tenantID {
		return ErrAPIKeyNotFound
	}
	key.LastUsedAt = &usedAt
	s.keys[keyID] = key
	s.lastUsed[keyID] = usedAt
	return nil
}

func (s *fakeAPIKeyStore) ListAPIKeys(_ context.Context, tenantID string) ([]identitydomain.APIKey, error) {
	out := make([]identitydomain.APIKey, 0)
	for _, key := range s.keys {
		if key.TenantID == tenantID {
			out = append(out, key)
		}
	}
	return out, nil
}

type fakeMerchants struct{ exists map[string]bool }

func (m fakeMerchants) Exists(_ context.Context, tenantID, merchantID string) (bool, error) {
	return m.exists[tenantID+"/"+merchantID], nil
}

type fakeAudit struct{ records []identitydomain.AuditRecord }

func (a *fakeAudit) Record(_ context.Context, rec identitydomain.AuditRecord) error {
	a.records = append(a.records, rec)
	return nil
}

type fakeUnitOfWork struct{}

func (fakeUnitOfWork) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func (fakeUnitOfWork) WithinTenantTx(ctx context.Context, tenantID string, fn func(context.Context) error) error {
	if tenantID == "" {
		return errors.New("tenant_id is required")
	}
	return fn(ctx)
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

type seqIDs struct{ n int }

func (g *seqIDs) NewID(prefix string) string {
	g.n++
	return prefix + "_" + string(rune('0'+g.n))
}

func newAPIKeyService(t *testing.T) (*APIKeyService, *fakeAPIKeyStore, *fakeAudit) {
	t.Helper()
	store := newFakeAPIKeyStore()
	audit := &fakeAudit{}
	service, err := NewAPIKeyService(APIKeyServiceDependencies{
		Store:      store,
		Merchants:  fakeMerchants{exists: map[string]bool{"ten_1/mer_1": true}},
		Audit:      audit,
		UnitOfWork: fakeUnitOfWork{},
		Clock:      fixedClock{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)},
		IDs:        &seqIDs{},
	})
	if err != nil {
		t.Fatalf("NewAPIKeyService() unexpected error = %v", err)
	}
	return service, store, audit
}

func TestAPIKeyServiceCreateStoresOnlyHashAndShowsSecretOnce(t *testing.T) {
	service, store, audit := newAPIKeyService(t)
	key, rawKey, err := service.Create(context.Background(), CreateAPIKeyCommand{
		TenantID:   "ten_1",
		MerchantID: "mer_1",
		Name:       "integration",
		Scopes:     []identitydomain.Scope{identitydomain.ScopePaymentsRead, identitydomain.ScopePaymentsWrite},
		Actor:      "admin-1",
	})
	if err != nil {
		t.Fatalf("Create() unexpected error = %v", err)
	}
	if !strings.HasPrefix(rawKey, "nexo_sk_") || !strings.HasPrefix(rawKey, key.Prefix) {
		t.Fatalf("raw key = %q, prefix = %q", rawKey, key.Prefix)
	}
	if key.ID == "" || key.TenantID != "ten_1" || key.MerchantID != "mer_1" || len(key.Scopes) != 2 {
		t.Fatalf("api key = %+v", key)
	}
	secret := strings.TrimPrefix(rawKey, key.Prefix)
	hash := store.hashes[key.ID]
	if len(hash) != saltLen+argon2KeyLen {
		t.Fatalf("stored hash length = %d, want %d", len(hash), saltLen+argon2KeyLen)
	}
	if strings.Contains(string(hash), secret) || string(hash) == rawKey {
		t.Fatal("stored hash contains the raw secret")
	}
	if !verifySecret(secret, hash) {
		t.Fatal("stored hash does not verify the secret")
	}

	if len(audit.records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(audit.records))
	}
	rec := audit.records[0]
	if rec.Action != "api_key.created" || rec.Actor != "admin-1" || rec.ResourceType != "api_key" || rec.ResourceID != key.ID {
		t.Fatalf("audit record = %+v", rec)
	}
	if strings.Contains(rec.Metadata, secret) || strings.Contains(rec.Metadata, rawKey) {
		t.Fatalf("audit metadata leaks secret: %s", rec.Metadata)
	}

	principal, err := service.Authenticate(context.Background(), rawKey)
	if err != nil {
		t.Fatalf("Authenticate() unexpected error = %v", err)
	}
	if principal.TenantID != "ten_1" || principal.MerchantID != "mer_1" || principal.AuthMethod != "api_key" {
		t.Fatalf("principal = %+v", principal)
	}
	if !principal.HasScope(identitydomain.ScopePaymentsRead) || !principal.HasScope(identitydomain.ScopePaymentsWrite) {
		t.Fatalf("principal scopes = %v", principal.Scopes)
	}
	if store.lastUsed[key.ID].IsZero() {
		t.Fatal("last_used_at was not updated")
	}

	tampered := rawKey[:len(rawKey)-1] + "x"
	if _, err := service.Authenticate(context.Background(), tampered); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("tampered key error = %v, want %v", err, ErrInvalidAPIKey)
	}
}

func TestAPIKeyServiceRevokedKeyDoesNotAuthenticate(t *testing.T) {
	service, store, audit := newAPIKeyService(t)
	key, rawKey, err := service.Create(context.Background(), CreateAPIKeyCommand{
		TenantID:   "ten_1",
		MerchantID: "mer_1",
		Name:       "integration",
		Scopes:     []identitydomain.Scope{identitydomain.ScopePaymentsRead},
		Actor:      "admin-1",
	})
	if err != nil {
		t.Fatalf("Create() unexpected error = %v", err)
	}
	if err := service.Revoke(context.Background(), "ten_1", key.ID, "admin-1"); err != nil {
		t.Fatalf("Revoke() unexpected error = %v", err)
	}
	if store.keys[key.ID].RevokedAt == nil {
		t.Fatal("revoked_at was not set")
	}
	if _, err := service.Authenticate(context.Background(), rawKey); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("revoked key error = %v, want %v", err, ErrInvalidAPIKey)
	}
	if len(audit.records) != 2 || audit.records[1].Action != "api_key.revoked" || audit.records[1].ResourceID != key.ID {
		t.Fatalf("audit records = %+v", audit.records)
	}
	if err := service.Revoke(context.Background(), "ten_1", key.ID, "admin-1"); err != nil {
		t.Fatalf("second Revoke() unexpected error = %v", err)
	}
	if len(audit.records) != 2 {
		t.Fatalf("idempotent revoke recorded another audit entry: %d", len(audit.records))
	}
	if err := service.Revoke(context.Background(), "ten_1", "missing", "admin-1"); !errors.Is(err, ErrAPIKeyNotFound) {
		t.Fatalf("revoke missing error = %v, want %v", err, ErrAPIKeyNotFound)
	}
}

func TestAPIKeyServiceValidation(t *testing.T) {
	service, _, _ := newAPIKeyService(t)
	if _, _, err := service.Create(context.Background(), CreateAPIKeyCommand{
		TenantID: "ten_1", MerchantID: "mer_missing", Name: "x", Actor: "admin-1",
	}); !errors.Is(err, ErrMerchantNotFound) {
		t.Fatalf("unknown merchant error = %v, want %v", err, ErrMerchantNotFound)
	}
	if _, _, err := service.Create(context.Background(), CreateAPIKeyCommand{
		TenantID: "ten_1", MerchantID: "mer_1", Name: "x", Scopes: []identitydomain.Scope{"bad:scope"}, Actor: "admin-1",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid scope error = %v, want %v", err, ErrInvalidArgument)
	}
	if _, err := service.Authenticate(context.Background(), "not-a-key"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("malformed key error = %v, want %v", err, ErrInvalidAPIKey)
	}
}
