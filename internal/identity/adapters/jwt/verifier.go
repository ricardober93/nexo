// Package identityjwt verifies OIDC-style JWT tokens against a JWKS and
// provides a local development issuer for tests and sandbox runs.
package identityjwt

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

const (
	algRS256     = "RS256"
	algES256     = "ES256"
	maxJWKSBytes = 1 << 20
)

// Config configures the OIDC/JWKS token verifier.
type Config struct {
	Issuer     string
	Audience   string
	JWKSURL    string
	HTTPClient *http.Client
	CacheTTL   time.Duration
	Now        func() time.Time
}

// Verifier validates JWTs against a cached JWKS document.
type Verifier struct {
	issuer   string
	audience string
	jwksURL  string
	client   *http.Client
	cacheTTL time.Duration
	now      func() time.Time

	mu        sync.Mutex
	keys      map[string]verificationKey
	fetchedAt time.Time
}

type verificationKey struct {
	alg string
	rsa *rsa.PublicKey
	ec  *ecdsa.PublicKey
}

type jwksDocument struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	X   string `json:"x"`
	Y   string `json:"y"`
	Crv string `json:"crv"`
}

// NewVerifier validates the configuration and builds the verifier.
func NewVerifier(cfg Config) (*Verifier, error) {
	if cfg.Issuer == "" || cfg.Audience == "" || cfg.JWKSURL == "" {
		return nil, errors.New("jwt verifier: issuer, audience and jwks url are required")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = 5 * time.Minute
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Verifier{
		issuer:   cfg.Issuer,
		audience: cfg.Audience,
		jwksURL:  cfg.JWKSURL,
		client:   client,
		cacheTTL: cacheTTL,
		now:      now,
		keys:     map[string]verificationKey{},
	}, nil
}

// Verify implements identity/application.TokenVerifier.
func (v *Verifier) Verify(ctx context.Context, rawToken string) (identitydomain.Principal, error) {
	return verifyToken(ctx, rawToken, v.issuer, v.audience, v.now, v.lookupKey)
}

func (v *Verifier) lookupKey(ctx context.Context, kid, alg string) (verificationKey, bool, error) {
	v.mu.Lock()
	key, found := v.keys[kid]
	fresh := !v.fetchedAt.IsZero() && time.Since(v.fetchedAt) < v.cacheTTL
	v.mu.Unlock()
	if found && fresh {
		return key, key.alg == alg, nil
	}

	keys, err := v.fetchKeys(ctx)
	if err != nil {
		return verificationKey{}, false, err
	}
	v.mu.Lock()
	v.keys = keys
	v.fetchedAt = time.Now()
	v.mu.Unlock()

	key, found = keys[kid]
	if !found {
		return verificationKey{}, false, nil
	}
	return key, key.alg == alg, nil
}

func (v *Verifier) fetchKeys(ctx context.Context) (map[string]verificationKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("jwks request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch jwks: unexpected status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read jwks: %w", err)
	}
	if len(raw) > maxJWKSBytes {
		return nil, errors.New("fetch jwks: response too large")
	}
	var doc jwksDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode jwks: %w", err)
	}
	keys := make(map[string]verificationKey, len(doc.Keys))
	for _, entry := range doc.Keys {
		if entry.Kid == "" || entry.Use == "enc" {
			continue
		}
		key, err := parseJWK(entry)
		if err != nil {
			continue
		}
		keys[entry.Kid] = key
	}
	return keys, nil
}

func leftPad32(raw []byte) []byte {
	out := make([]byte, 32)
	copy(out[32-len(raw):], raw)
	return out
}

func parseJWK(entry jwk) (verificationKey, error) {
	alg := entry.Alg
	if alg == "" {
		switch entry.Kty {
		case "RSA":
			alg = algRS256
		case "EC":
			alg = algES256
		}
	}
	if alg != algRS256 && alg != algES256 {
		return verificationKey{}, fmt.Errorf("unsupported jwk algorithm %q", alg)
	}
	switch entry.Kty {
	case "RSA":
		if alg != algRS256 {
			return verificationKey{}, errors.New("RSA jwk requires RS256")
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(entry.N)
		if err != nil || len(nBytes) == 0 {
			return verificationKey{}, errors.New("invalid RSA modulus")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(entry.E)
		if err != nil || len(eBytes) == 0 {
			return verificationKey{}, errors.New("invalid RSA exponent")
		}
		e := new(big.Int).SetBytes(eBytes)
		if !e.IsInt64() || e.Int64() <= 0 {
			return verificationKey{}, errors.New("invalid RSA exponent")
		}
		return verificationKey{
			alg: algRS256,
			rsa: &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(e.Int64())},
		}, nil
	case "EC":
		if alg != algES256 || entry.Crv != "P-256" {
			return verificationKey{}, errors.New("EC jwk requires ES256 and P-256")
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(xBytes) == 0 || len(xBytes) > 32 {
			return verificationKey{}, errors.New("invalid EC x")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(entry.Y)
		if err != nil || len(yBytes) == 0 || len(yBytes) > 32 {
			return verificationKey{}, errors.New("invalid EC y")
		}
		point := make([]byte, 0, 1+32+32)
		point = append(point, 0x04)
		point = append(point, leftPad32(xBytes)...)
		point = append(point, leftPad32(yBytes)...)
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
		if err != nil {
			return verificationKey{}, errors.New("invalid EC public key")
		}
		return verificationKey{alg: algES256, ec: pub}, nil
	default:
		return verificationKey{}, fmt.Errorf("unsupported jwk key type %q", entry.Kty)
	}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type tokenClaims struct {
	Issuer     string          `json:"iss"`
	Audience   json.RawMessage `json:"aud"`
	ExpiresAt  int64           `json:"exp"`
	NotBefore  int64           `json:"nbf"`
	IssuedAt   int64           `json:"iat"`
	Subject    string          `json:"sub"`
	TenantID   string          `json:"tenant_id"`
	MerchantID string          `json:"merchant_id"`
	Roles      []string        `json:"roles"`
	Scopes     []string        `json:"scopes"`
}

type keyLookupFunc func(ctx context.Context, kid, alg string) (verificationKey, bool, error)

func verifyToken(
	ctx context.Context,
	rawToken, issuer, audience string,
	now func() time.Time,
	lookup keyLookupFunc,
) (identitydomain.Principal, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return identitydomain.Principal{}, fmt.Errorf("%w: malformed token", identityapplication.ErrInvalidToken)
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return identitydomain.Principal{}, fmt.Errorf("%w: malformed header", identityapplication.ErrInvalidToken)
	}
	var header jwtHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return identitydomain.Principal{}, fmt.Errorf("%w: malformed header", identityapplication.ErrInvalidToken)
	}
	if header.Alg != algRS256 && header.Alg != algES256 {
		return identitydomain.Principal{}, fmt.Errorf("%w: algorithm %q is not allowed", identityapplication.ErrInvalidToken, header.Alg)
	}
	if header.Kid == "" {
		return identitydomain.Principal{}, fmt.Errorf("%w: missing kid", identityapplication.ErrInvalidToken)
	}
	key, ok, err := lookup(ctx, header.Kid, header.Alg)
	if err != nil {
		return identitydomain.Principal{}, fmt.Errorf("%w: jwks lookup failed", identityapplication.ErrInvalidToken)
	}
	if !ok {
		return identitydomain.Principal{}, fmt.Errorf("%w: unknown signing key", identityapplication.ErrInvalidToken)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return identitydomain.Principal{}, fmt.Errorf("%w: malformed signature", identityapplication.ErrInvalidToken)
	}
	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	switch header.Alg {
	case algRS256:
		if key.rsa == nil || rsa.VerifyPKCS1v15(key.rsa, crypto.SHA256, digest[:], signature) != nil {
			return identitydomain.Principal{}, fmt.Errorf("%w: invalid signature", identityapplication.ErrInvalidToken)
		}
	case algES256:
		if key.ec == nil || len(signature) != 64 {
			return identitydomain.Principal{}, fmt.Errorf("%w: invalid signature", identityapplication.ErrInvalidToken)
		}
		r := new(big.Int).SetBytes(signature[:32])
		s := new(big.Int).SetBytes(signature[32:])
		if !ecdsa.Verify(key.ec, digest[:], r, s) {
			return identitydomain.Principal{}, fmt.Errorf("%w: invalid signature", identityapplication.ErrInvalidToken)
		}
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return identitydomain.Principal{}, fmt.Errorf("%w: malformed payload", identityapplication.ErrInvalidToken)
	}
	var claims tokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return identitydomain.Principal{}, fmt.Errorf("%w: malformed payload", identityapplication.ErrInvalidToken)
	}
	if claims.Issuer != issuer {
		return identitydomain.Principal{}, fmt.Errorf("%w: unexpected issuer", identityapplication.ErrInvalidToken)
	}
	audiences, err := parseAudience(claims.Audience)
	if err != nil || !containsString(audiences, audience) {
		return identitydomain.Principal{}, fmt.Errorf("%w: unexpected audience", identityapplication.ErrInvalidToken)
	}
	current := now().Unix()
	if claims.ExpiresAt == 0 || current >= claims.ExpiresAt {
		return identitydomain.Principal{}, fmt.Errorf("%w: token expired", identityapplication.ErrInvalidToken)
	}
	if claims.NotBefore != 0 && current < claims.NotBefore {
		return identitydomain.Principal{}, fmt.Errorf("%w: token not yet valid", identityapplication.ErrInvalidToken)
	}
	if claims.Subject == "" || claims.TenantID == "" {
		return identitydomain.Principal{}, fmt.Errorf("%w: missing subject or tenant", identityapplication.ErrInvalidToken)
	}
	roles := make([]identitydomain.Role, 0, len(claims.Roles))
	for _, rawRole := range claims.Roles {
		role := identitydomain.Role(rawRole)
		if !role.IsValid() {
			return identitydomain.Principal{}, fmt.Errorf("%w: invalid role", identityapplication.ErrInvalidToken)
		}
		roles = append(roles, role)
	}
	scopes := make([]identitydomain.Scope, 0, len(claims.Scopes))
	for _, rawScope := range claims.Scopes {
		scope := identitydomain.Scope(rawScope)
		if !scope.IsValid() {
			return identitydomain.Principal{}, fmt.Errorf("%w: invalid scope", identityapplication.ErrInvalidToken)
		}
		scopes = append(scopes, scope)
	}
	return identitydomain.Principal{
		TenantID:   claims.TenantID,
		Subject:    claims.Subject,
		MerchantID: claims.MerchantID,
		Roles:      roles,
		Scopes:     scopes,
		AuthMethod: "jwt",
	}, nil
}

func parseAudience(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("missing aud")
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, nil
	}
	return nil, errors.New("invalid aud")
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

var _ identityapplication.TokenVerifier = (*Verifier)(nil)
