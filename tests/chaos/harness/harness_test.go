//go:build chaos

package harness

import "testing"

func TestValidateDestinationRejectsExternalTargets(t *testing.T) {
	if err := ValidateDestination("https://example.com/api", false); err == nil {
		t.Fatal("ValidateDestination(example.com) error = nil, want rejection")
	}
	if err := ValidateDestination("https://203.0.113.10:443", false); err == nil {
		t.Fatal("ValidateDestination(public ip) error = nil, want rejection")
	}
	if err := ValidateDestination("https://example.com/api", true); err != nil {
		t.Fatalf("ValidateDestination(example.com, allowExternal=true) error = %v", err)
	}
	for _, raw := range []string{
		"http://127.0.0.1:8080",
		"http://localhost:8474",
		"http://[::1]:9092",
		"http://host.docker.internal:18181",
		"postgres://nexo:nexo@127.0.0.1:55432/nexo?sslmode=disable",
		"kafka:9092",
	} {
		if err := ValidateDestination(raw, false); err != nil {
			t.Fatalf("ValidateDestination(%q) error = %v, want local", raw, err)
		}
	}
}
