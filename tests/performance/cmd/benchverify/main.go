// Command benchverify verifies the financial invariants of a running load-test
// stack and writes the invariant report as JSON.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

func main() {
	apiURL := flag.String("api-url", os.Getenv("NEXO_BENCH_API_URL"), "Nexo API base URL")
	providersRaw := flag.String("providers", os.Getenv("NEXO_BENCH_PROVIDERS"), "comma-separated provider=url pairs")
	token := flag.String("token", os.Getenv("NEXO_BENCH_TOKEN"), "bearer token (minted from /_dev/tokens when empty)")
	output := flag.String("output", "", "output JSON path (defaults to stdout)")
	windowHours := flag.Int("window-hours", 24, "statement lookback window in hours")
	timeout := flag.Duration("timeout", 5*time.Minute, "maximum time to verify all invariants")
	flag.Parse()
	if strings.TrimSpace(*apiURL) == "" {
		fmt.Fprintln(os.Stderr, "benchverify: -api-url is required")
		os.Exit(2)
	}
	providers, err := parseProviders(*providersRaw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "benchverify: %v\n", err)
		os.Exit(2)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	if *token == "" {
		minted, err := mintToken(client, *apiURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "benchverify: %v\n", err)
			os.Exit(1)
		}
		*token = minted
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	report := harness.VerifyFinancialInvariants(ctx, harness.InvariantOptions{
		APIURL:     *apiURL,
		Token:      *token,
		Providers:  providers,
		HTTPClient: client,
		From:       time.Now().UTC().Add(-time.Duration(*windowHours) * time.Hour),
		To:         time.Now().UTC().Add(time.Hour),
	})
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "benchverify: encode report: %v\n", err)
		os.Exit(1)
	}
	raw = append(raw, '\n')
	if *output == "" {
		_, _ = os.Stdout.Write(raw)
		return
	}
	if err := os.WriteFile(*output, raw, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "benchverify: write report: %v\n", err)
		os.Exit(1)
	}
}

func parseProviders(raw string) (map[string]string, error) {
	providers := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("invalid provider entry %q", pair)
		}
		providers[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	if len(providers) == 0 {
		return nil, fmt.Errorf("at least one provider=url pair is required")
	}
	return providers, nil
}

func mintToken(client *http.Client, apiURL string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"tenant_id":   "ten_dev",
		"merchant_id": "mer_dev",
		"subject":     "bench-verifier",
		"roles":       []string{"admin"},
	})
	resp, err := client.Post(strings.TrimRight(apiURL, "/")+"/_dev/tokens", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("mint token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("mint token status %d", resp.StatusCode)
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode token: %w", err)
	}
	if payload.Token == "" {
		return "", fmt.Errorf("mint token returned empty token")
	}
	return payload.Token, nil
}
