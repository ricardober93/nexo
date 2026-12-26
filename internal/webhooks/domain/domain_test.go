package domain

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

type staticResolver map[string][]netip.Addr

func (r staticResolver) LookupIPAddr(_ context.Context, host string) ([]netip.Addr, error) {
	return r[host], nil
}

func TestSignatureSignVerify(t *testing.T) {
	secret := []byte("top-secret")
	body := []byte(`{"event":"payment.captured.v1"}`)
	now := time.Unix(1_700_000_000, 0)
	sig := Sign(secret, now.Unix(), body)
	if err := Verify(secret, now.Unix(), body, sig, now, 5*time.Minute); err != nil {
		t.Fatalf("Verify() unexpected error = %v", err)
	}
	if err := Verify(secret, now.Unix(), []byte(`{"event":"tampered"}`), sig, now, 5*time.Minute); err == nil {
		t.Fatal("Verify() tampered body error = nil, want error")
	}
	old := now.Add(-10 * time.Minute)
	if err := Verify(secret, old.Unix(), body, Sign(secret, old.Unix(), body), now, 5*time.Minute); err == nil {
		t.Fatal("Verify() old timestamp error = nil, want error")
	}
}

func TestSignatureKnownVectorMatchesSDKGuide(t *testing.T) {
	sig := Sign([]byte("whsec_sandbox_ejemplo"), 1_700_000_000, []byte(`{"id":"evt_01","type":"payment.captured.v1"}`))
	if sig.V1 != "fe7695f5bf3bc0b32cb05a640b588e0925f99693a4be83bce43d4511323a8737" {
		t.Fatalf("Sign() v1 = %q, want the vector documented in docs/guides/webhooks.md", sig.V1)
	}
}

func TestValidateDestinationRejectsPrivateAndInsecureTargets(t *testing.T) {
	ctx := context.Background()
	resolver := staticResolver{
		"private.test": {netip.MustParseAddr("10.1.2.3")},
		"public.test":  {netip.MustParseAddr("93.184.216.34")},
	}
	cases := []struct {
		name         string
		rawURL       string
		allowPrivate bool
		wantErr      bool
	}{
		{"loopback", "https://127.0.0.1/hook", false, true},
		{"private", "https://private.test/hook", false, true},
		{"metadata", "https://169.254.169.254/latest", false, true},
		{"cgnat", "https://100.64.0.1/hook", false, true},
		{"http", "http://public.test/hook", false, true},
		{"dev http", "http://private.test/hook", true, false},
		{"public", "https://public.test/hook", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, err := ValidateDestination(ctx, tc.rawURL, resolver, tc.allowPrivate)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ValidateDestination() error = nil, target = %+v", target)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateDestination() unexpected error = %v", err)
			}
			if target.Port == "" || !target.IP.IsValid() {
				t.Fatalf("target = %+v", target)
			}
		})
	}
}
