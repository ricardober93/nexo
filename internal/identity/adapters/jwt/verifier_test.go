package identityjwt

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
)

func TestVerifierValidExpiredTamperedAndAlgorithm(t *testing.T) {
	issuer, err := NewDevIssuer("nexo-test", "nexo-api")
	if err != nil {
		t.Fatalf("NewDevIssuer() unexpected error = %v", err)
	}
	server := httptest.NewServer(issuer.JWKSHandler())
	t.Cleanup(server.Close)

	verifier, err := NewVerifier(Config{Issuer: "nexo-test", Audience: "nexo-api", JWKSURL: server.URL})
	if err != nil {
		t.Fatalf("NewVerifier() unexpected error = %v", err)
	}
	ctx := context.Background()

	valid, err := issuer.Sign(SignClaims{Subject: "user-1", TenantID: "ten_1", Roles: []string{"admin"}})
	if err != nil {
		t.Fatalf("Sign() unexpected error = %v", err)
	}
	principal, err := verifier.Verify(ctx, valid)
	if err != nil {
		t.Fatalf("Verify(valid) unexpected error = %v", err)
	}
	if principal.TenantID != "ten_1" || principal.Subject != "user-1" || principal.AuthMethod != "jwt" || !principal.HasRole("admin") {
		t.Fatalf("principal = %+v", principal)
	}

	expired, err := issuer.Sign(SignClaims{
		Subject:   "user-1",
		TenantID:  "ten_1",
		Roles:     []string{"viewer"},
		ExpiresAt: time.Now().Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("Sign(expired) unexpected error = %v", err)
	}
	if _, err := verifier.Verify(ctx, expired); !errors.Is(err, identityapplication.ErrInvalidToken) {
		t.Fatalf("Verify(expired) error = %v, want %v", err, identityapplication.ErrInvalidToken)
	}

	parts := strings.Split(valid, ".")
	if len(parts) != 3 {
		t.Fatalf("token parts = %d", len(parts))
	}
	replacement := "A"
	if strings.HasPrefix(parts[2], "A") {
		replacement = "B"
	}
	tampered := parts[0] + "." + parts[1] + "." + replacement + parts[2][1:]
	if _, err := verifier.Verify(ctx, tampered); !errors.Is(err, identityapplication.ErrInvalidToken) {
		t.Fatalf("Verify(tampered) error = %v, want %v", err, identityapplication.ErrInvalidToken)
	}

	wrongIssuer, err := issuer.Sign(SignClaims{Subject: "user-1", TenantID: "ten_1", Roles: []string{"admin"}, Issuer: "other-issuer"})
	if err != nil {
		t.Fatalf("Sign(wrong issuer) unexpected error = %v", err)
	}
	if _, err := verifier.Verify(ctx, wrongIssuer); !errors.Is(err, identityapplication.ErrInvalidToken) {
		t.Fatalf("Verify(wrong issuer) error = %v, want %v", err, identityapplication.ErrInvalidToken)
	}

	wrongAudience, err := issuer.Sign(SignClaims{Subject: "user-1", TenantID: "ten_1", Roles: []string{"admin"}, Audience: "other-audience"})
	if err != nil {
		t.Fatalf("Sign(wrong audience) unexpected error = %v", err)
	}
	if _, err := verifier.Verify(ctx, wrongAudience); !errors.Is(err, identityapplication.ErrInvalidToken) {
		t.Fatalf("Verify(wrong audience) error = %v, want %v", err, identityapplication.ErrInvalidToken)
	}

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","kid":"dev-key-1","typ":"JWT"}`))
	payload := parts[1]
	hsToken := header + "." + payload + ".AAAA"
	if _, err := verifier.Verify(ctx, hsToken); !errors.Is(err, identityapplication.ErrInvalidToken) {
		t.Fatalf("Verify(HS256) error = %v, want %v", err, identityapplication.ErrInvalidToken)
	}
	noneHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"dev-key-1","typ":"JWT"}`))
	if _, err := verifier.Verify(ctx, noneHeader+"."+payload+"."); !errors.Is(err, identityapplication.ErrInvalidToken) {
		t.Fatalf("Verify(none) error = %v, want %v", err, identityapplication.ErrInvalidToken)
	}
}

func TestVerifierES256(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() unexpected error = %v", err)
	}
	publicBytes, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatalf("PublicKey.Bytes() unexpected error = %v", err)
	}
	doc := jwksDocument{Keys: []jwk{{
		Kty: "EC",
		Kid: "ec-key-1",
		Alg: "ES256",
		Use: "sig",
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(publicBytes[1:33]),
		Y:   base64.RawURLEncoding.EncodeToString(publicBytes[33:65]),
	}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(doc)
	}))
	t.Cleanup(server.Close)

	verifier, err := NewVerifier(Config{Issuer: "nexo-test", Audience: "nexo-api", JWKSURL: server.URL})
	if err != nil {
		t.Fatalf("NewVerifier() unexpected error = %v", err)
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","kid":"ec-key-1","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{
		"iss":       "nexo-test",
		"aud":       "nexo-api",
		"sub":       "user-ec",
		"tenant_id": "ten_ec",
		"roles":     []string{"operator"},
		"exp":       time.Now().Add(time.Hour).Unix(),
	})
	payload := base64.RawURLEncoding.EncodeToString(claims)
	signingInput := header + "." + payload
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign() unexpected error = %v", err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)

	principal, err := verifier.Verify(context.Background(), token)
	if err != nil {
		t.Fatalf("Verify(ES256) unexpected error = %v", err)
	}
	if principal.TenantID != "ten_ec" || !principal.HasRole("operator") {
		t.Fatalf("principal = %+v", principal)
	}
}
