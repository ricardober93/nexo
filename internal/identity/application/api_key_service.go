package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

const apiKeyRawPrefix = "nexo_sk_"

// APIKeyServiceDependencies groups the collaborators of APIKeyService.
type APIKeyServiceDependencies struct {
	Store      APIKeyStore
	Merchants  MerchantDirectory
	Audit      AuditRecorder
	UnitOfWork UnitOfWork
	Clock      Clock
	IDs        IDGenerator
}

// APIKeyService manages merchant API keys and authenticates them.
type APIKeyService struct {
	store     APIKeyStore
	merchants MerchantDirectory
	audit     AuditRecorder
	uow       UnitOfWork
	clock     Clock
	ids       IDGenerator
}

// NewAPIKeyService validates dependencies and builds the service.
func NewAPIKeyService(deps APIKeyServiceDependencies) (*APIKeyService, error) {
	if deps.Store == nil || deps.Merchants == nil || deps.Audit == nil ||
		deps.UnitOfWork == nil || deps.Clock == nil || deps.IDs == nil {
		return nil, errors.New("api key service: missing dependency")
	}
	return &APIKeyService{
		store:     deps.Store,
		merchants: deps.Merchants,
		audit:     deps.Audit,
		uow:       deps.UnitOfWork,
		clock:     deps.Clock,
		ids:       deps.IDs,
	}, nil
}

// CreateAPIKeyCommand creates an API key for a merchant.
type CreateAPIKeyCommand struct {
	TenantID   string
	MerchantID string
	Name       string
	Scopes     []identitydomain.Scope
	Actor      string
}

// Create stores a hashed API key, records the audit entry and returns the raw
// secret once.
func (s *APIKeyService) Create(ctx context.Context, cmd CreateAPIKeyCommand) (identitydomain.APIKey, string, error) {
	if cmd.TenantID == "" || cmd.MerchantID == "" || strings.TrimSpace(cmd.Name) == "" {
		return identitydomain.APIKey{}, "", fmt.Errorf("%w: tenant, merchant and name are required", ErrInvalidArgument)
	}
	scopes, err := validateScopes(cmd.Scopes)
	if err != nil {
		return identitydomain.APIKey{}, "", err
	}
	keyID, err := randomKeyID()
	if err != nil {
		return identitydomain.APIKey{}, "", fmt.Errorf("generate api key id: %w", err)
	}
	secret, err := randomSecret()
	if err != nil {
		return identitydomain.APIKey{}, "", fmt.Errorf("generate api key secret: %w", err)
	}
	hash, err := hashSecret(secret)
	if err != nil {
		return identitydomain.APIKey{}, "", fmt.Errorf("hash api key secret: %w", err)
	}
	now := s.clock.Now().UTC()
	actor := cmd.Actor
	if actor == "" {
		actor = "system"
	}
	key := identitydomain.APIKey{
		ID:         keyID,
		TenantID:   cmd.TenantID,
		MerchantID: cmd.MerchantID,
		Name:       cmd.Name,
		Scopes:     scopes,
		Prefix:     apiKeyRawPrefix + keyID + "_",
		CreatedAt:  now,
	}
	rawKey := key.Prefix + secret
	metadata, err := json.Marshal(map[string]any{
		"merchant_id": key.MerchantID,
		"name":        key.Name,
		"prefix":      key.Prefix,
		"scopes":      scopeStrings(key.Scopes),
	})
	if err != nil {
		return identitydomain.APIKey{}, "", fmt.Errorf("encode audit metadata: %w", err)
	}

	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		exists, err := s.merchants.Exists(ctx, cmd.TenantID, cmd.MerchantID)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("%w: %s", ErrMerchantNotFound, cmd.MerchantID)
		}
		if err := s.store.CreateAPIKey(ctx, key, hash); err != nil {
			return err
		}
		return s.audit.Record(ctx, identitydomain.AuditRecord{
			ID:           s.ids.NewID("aud"),
			TenantID:     key.TenantID,
			Actor:        actor,
			Action:       "api_key.created",
			ResourceType: "api_key",
			ResourceID:   key.ID,
			Metadata:     string(metadata),
			CreatedAt:    now,
		})
	})
	if err != nil {
		return identitydomain.APIKey{}, "", err
	}
	return key, rawKey, nil
}

// Revoke marks an API key as revoked and records the audit entry.
func (s *APIKeyService) Revoke(ctx context.Context, tenantID, keyID, actor string) error {
	if tenantID == "" || keyID == "" {
		return fmt.Errorf("%w: tenant and key id are required", ErrInvalidArgument)
	}
	if actor == "" {
		actor = "system"
	}
	now := s.clock.Now().UTC()
	return s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		key, err := s.store.GetAPIKey(ctx, tenantID, keyID)
		if err != nil {
			return err
		}
		if key.RevokedAt != nil {
			return nil
		}
		changed, err := s.store.RevokeAPIKey(ctx, tenantID, keyID, now)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		metadata, err := json.Marshal(map[string]any{
			"key_id":      key.ID,
			"merchant_id": key.MerchantID,
			"prefix":      key.Prefix,
		})
		if err != nil {
			return fmt.Errorf("encode audit metadata: %w", err)
		}
		return s.audit.Record(ctx, identitydomain.AuditRecord{
			ID:           s.ids.NewID("aud"),
			TenantID:     tenantID,
			Actor:        actor,
			Action:       "api_key.revoked",
			ResourceType: "api_key",
			ResourceID:   keyID,
			Metadata:     string(metadata),
			CreatedAt:    now,
		})
	})
}

// Authenticate resolves a raw API key into a principal and updates last_used_at.
func (s *APIKeyService) Authenticate(ctx context.Context, rawKey string) (identitydomain.Principal, error) {
	keyID, secret, err := parseRawAPIKey(rawKey)
	if err != nil {
		return identitydomain.Principal{}, err
	}
	key, hash, err := s.store.GetAPIKeyByID(ctx, keyID)
	if errors.Is(err, ErrAPIKeyNotFound) {
		return identitydomain.Principal{}, ErrInvalidAPIKey
	}
	if err != nil {
		return identitydomain.Principal{}, err
	}
	if key.RevokedAt != nil || !verifySecret(secret, hash) {
		return identitydomain.Principal{}, ErrInvalidAPIKey
	}
	now := s.clock.Now().UTC()
	err = s.uow.WithinTenantTx(ctx, key.TenantID, func(ctx context.Context) error {
		return s.store.UpdateLastUsed(ctx, key.TenantID, key.ID, now)
	})
	if err != nil {
		return identitydomain.Principal{}, err
	}
	return identitydomain.Principal{
		TenantID:   key.TenantID,
		Subject:    "api_key:" + key.ID,
		MerchantID: key.MerchantID,
		Scopes:     append([]identitydomain.Scope(nil), key.Scopes...),
		AuthMethod: "api_key",
	}, nil
}

// List returns the API keys of a tenant without secrets.
func (s *APIKeyService) List(ctx context.Context, tenantID string) ([]identitydomain.APIKey, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant is required", ErrInvalidArgument)
	}
	var keys []identitydomain.APIKey
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var listErr error
		keys, listErr = s.store.ListAPIKeys(ctx, tenantID)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func parseRawAPIKey(raw string) (string, string, error) {
	if !strings.HasPrefix(raw, apiKeyRawPrefix) {
		return "", "", ErrInvalidAPIKey
	}
	rest := strings.TrimPrefix(raw, apiKeyRawPrefix)
	parts := strings.SplitN(rest, "_", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", ErrInvalidAPIKey
	}
	return parts[0], parts[1], nil
}

func randomKeyID() (string, error) {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func randomSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func validateScopes(scopes []identitydomain.Scope) ([]identitydomain.Scope, error) {
	out := make([]identitydomain.Scope, 0, len(scopes))
	seen := make(map[identitydomain.Scope]bool, len(scopes))
	for _, scope := range scopes {
		if !scope.IsValid() {
			return nil, fmt.Errorf("%w: invalid scope %q", ErrInvalidArgument, scope)
		}
		if seen[scope] {
			return nil, fmt.Errorf("%w: duplicate scope %q", ErrInvalidArgument, scope)
		}
		seen[scope] = true
		out = append(out, scope)
	}
	return out, nil
}

func scopeStrings(scopes []identitydomain.Scope) []string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		out = append(out, string(scope))
	}
	return out
}
