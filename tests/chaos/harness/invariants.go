// Package harness contains the reproducible chaos environment and the
// financial invariant checks shared with performance tests.
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InvariantReport summarizes the financial invariants verified against the
// public API and the provider simulators.
type InvariantReport struct {
	PaymentsChecked           int      `json:"payments_checked"`
	LedgerEntriesChecked      int      `json:"ledger_entries_checked"`
	ExternalOperationsChecked int      `json:"external_operations_checked"`
	Violations                []string `json:"violations"`
}

// OK reports whether every invariant passed.
func (r InvariantReport) OK() bool {
	return len(r.Violations) == 0
}

// InvariantOptions configures VerifyFinancialInvariants.
type InvariantOptions struct {
	APIURL     string
	Token      string
	Providers  map[string]string
	HTTPClient *http.Client
	From       time.Time
	To         time.Time
}

type moneyView struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type paymentView struct {
	ID             string    `json:"id"`
	MerchantID     string    `json:"merchant_id"`
	Amount         moneyView `json:"amount"`
	Status         string    `json:"status"`
	CapturedAmount moneyView `json:"captured_amount"`
	RefundedAmount moneyView `json:"refunded_amount"`
	Reference      string    `json:"reference"`
}

type paymentsPageView struct {
	Data       []paymentView `json:"data"`
	NextCursor string        `json:"next_cursor"`
}

type attemptView struct {
	ID                string `json:"id"`
	PaymentID         string `json:"payment_id"`
	ProviderID        string `json:"provider_id"`
	Operation         string `json:"operation"`
	Status            string `json:"status"`
	ProviderReference string `json:"provider_reference"`
}

type providerOperationView struct {
	ID                string `json:"id"`
	PaymentID         string `json:"payment_id"`
	ProviderID        string `json:"provider_id"`
	Type              string `json:"type"`
	State             string `json:"state"`
	ProviderReference string `json:"provider_reference"`
}

type postingView struct {
	AccountID string    `json:"account_id"`
	Direction string    `json:"direction"`
	Amount    moneyView `json:"amount"`
}

type ledgerEntryView struct {
	ID         string        `json:"id"`
	PaymentID  string        `json:"payment_id"`
	SourceType string        `json:"source_type"`
	Postings   []postingView `json:"postings"`
}

type timelineView struct {
	Attempts           []attemptView           `json:"attempts"`
	ProviderOperations []providerOperationView `json:"provider_operations"`
	LedgerEntries      []ledgerEntryView       `json:"ledger_entries"`
}

type statementLineView struct {
	ProviderReference string `json:"provider_reference"`
	IdempotencyKey    string `json:"idempotency_key"`
	Operation         string `json:"operation"`
	Status            string `json:"status"`
	Amount            int64  `json:"amount"`
	Currency          string `json:"currency"`
}

// VerifyFinancialInvariants checks that there are no duplicate charges,
// balanced journal entries, no confirmed payment without a ledger entry and
// coherent provider references using only public API and simulator endpoints.
func VerifyFinancialInvariants(ctx context.Context, opts InvariantOptions) InvariantReport {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	report := InvariantReport{Violations: []string{}}
	addViolation := func(format string, args ...any) {
		report.Violations = append(report.Violations, fmt.Sprintf(format, args...))
	}

	payments, err := listAllPayments(ctx, client, opts.APIURL, opts.Token)
	if err != nil {
		addViolation("list payments: %v", err)
		return report
	}
	report.PaymentsChecked = len(payments)

	statements := make(map[string][]statementLineView, len(opts.Providers))
	from := opts.From
	to := opts.To
	if from.IsZero() {
		from = time.Now().UTC().Add(-24 * time.Hour)
	}
	if to.IsZero() {
		to = time.Now().UTC().Add(24 * time.Hour)
	}
	providerIDs := make([]string, 0, len(opts.Providers))
	for providerID := range opts.Providers {
		providerIDs = append(providerIDs, providerID)
	}
	sort.Strings(providerIDs)
	for _, providerID := range providerIDs {
		lines, statementErr := fetchStatement(ctx, client, opts.Providers[providerID], providerID, from, to)
		if statementErr != nil {
			addViolation("provider %s statement: %v", providerID, statementErr)
			continue
		}
		statements[providerID] = lines
	}

	statementByRef := make(map[string]statementLineView)
	statementByKey := make(map[string]statementLineView)
	internalRefs := make(map[string]bool)
	for _, providerID := range providerIDs {
		for _, line := range statements[providerID] {
			report.ExternalOperationsChecked++
			key := providerID + "|" + line.ProviderReference
			if line.ProviderReference != "" {
				if previous, exists := statementByRef[key]; exists && previous.Status == "SUCCEEDED" && line.Status == "SUCCEEDED" {
					addViolation("duplicate external operation reference %s for %s", line.ProviderReference, providerID)
				}
				statementByRef[key] = line
			}
			if line.IdempotencyKey != "" {
				idKey := providerID + "|" + line.Operation + "|" + line.IdempotencyKey
				if previous, exists := statementByKey[idKey]; exists && previous.Status == "SUCCEEDED" && line.Status == "SUCCEEDED" {
					addViolation("duplicate external idempotency key %s for %s", line.IdempotencyKey, providerID)
				}
				statementByKey[idKey] = line
			}
		}
	}

	for _, payment := range payments {
		timeline, timelineErr := fetchTimeline(ctx, client, opts.APIURL, opts.Token, payment.ID)
		if timelineErr != nil {
			addViolation("payment %s timeline: %v", payment.ID, timelineErr)
			continue
		}

		successfulAuthorize := 0
		successfulCapture := 0
		successfulAttemptAuthorize := 0
		successfulAttemptCapture := 0
		for _, attempt := range timeline.Attempts {
			if attempt.Status == "SUCCEEDED" && attempt.ProviderReference == "" {
				addViolation("payment %s attempt %s succeeded without provider reference", payment.ID, attempt.ID)
			}
			if attempt.Status == "SUCCEEDED" && attempt.Operation == "AUTHORIZE" {
				successfulAttemptAuthorize++
			}
			if attempt.Status == "SUCCEEDED" && attempt.Operation == "CAPTURE" {
				successfulAttemptCapture++
			}
		}
		if successfulAttemptAuthorize > 1 {
			addViolation("payment %s has %d successful authorize attempts", payment.ID, successfulAttemptAuthorize)
		}
		if successfulAttemptCapture > 1 {
			addViolation("payment %s has %d successful capture attempts", payment.ID, successfulAttemptCapture)
		}

		for _, op := range timeline.ProviderOperations {
			if op.State == "SUCCEEDED" && op.ProviderReference == "" {
				addViolation("payment %s provider operation %s succeeded without reference", payment.ID, op.ID)
			}
			if op.State == "SUCCEEDED" && op.Type == "AUTHORIZE" {
				successfulAuthorize++
			}
			if op.State == "SUCCEEDED" && op.Type == "CAPTURE" {
				successfulCapture++
			}
			if op.ProviderReference != "" {
				internalRefs[op.ProviderID+"|"+op.ProviderReference] = true
				if op.State == "SUCCEEDED" {
					line, ok := statementByRef[op.ProviderID+"|"+op.ProviderReference]
					if !ok {
						addViolation("payment %s provider operation %s reference %s missing from external statement", payment.ID, op.ID, op.ProviderReference)
					} else if line.Status != "SUCCEEDED" || line.Operation != op.Type {
						addViolation("payment %s provider operation %s reference %s disagrees with external statement (%s/%s)", payment.ID, op.ID, op.ProviderReference, line.Operation, line.Status)
					}
				}
			}
		}
		if successfulAuthorize > 1 {
			addViolation("payment %s has %d successful external authorizations", payment.ID, successfulAuthorize)
		}
		if successfulCapture > 1 {
			addViolation("payment %s has %d successful external captures", payment.ID, successfulCapture)
		}

		hasCaptureEntry := false
		for _, entry := range timeline.LedgerEntries {
			report.LedgerEntriesChecked++
			if entry.SourceType == "capture" {
				hasCaptureEntry = true
			}
			var debits, credits int64
			for _, posting := range entry.Postings {
				switch posting.Direction {
				case "DEBIT":
					debits += posting.Amount.MinorUnits
				case "CREDIT":
					credits += posting.Amount.MinorUnits
				default:
					addViolation("ledger entry %s of payment %s has unknown direction %q", entry.ID, payment.ID, posting.Direction)
				}
			}
			if debits <= 0 || debits != credits {
				addViolation("ledger entry %s of payment %s is unbalanced: debits=%d credits=%d", entry.ID, payment.ID, debits, credits)
			}
		}

		switch payment.Status {
		case "CAPTURED", "PARTIALLY_REFUNDED", "REFUNDED":
			if successfulAuthorize == 0 || successfulCapture == 0 {
				addViolation("payment %s is %s without successful authorize/capture operations", payment.ID, payment.Status)
			}
			if payment.CapturedAmount.MinorUnits <= 0 {
				addViolation("payment %s is %s without captured amount", payment.ID, payment.Status)
			}
			if !hasCaptureEntry {
				addViolation("payment %s is %s without a capture ledger entry", payment.ID, payment.Status)
			}
		case "AUTHORIZED":
			if successfulAuthorize == 0 {
				addViolation("payment %s is AUTHORIZED without a successful authorization", payment.ID)
			}
		}
	}

	for _, providerID := range providerIDs {
		for _, line := range statements[providerID] {
			if line.Status != "SUCCEEDED" {
				continue
			}
			if line.Operation != "AUTHORIZE" && line.Operation != "CAPTURE" {
				continue
			}
			if line.ProviderReference != "" && !internalRefs[providerID+"|"+line.ProviderReference] {
				addViolation("external %s operation %s of %s has no internal reference", line.Operation, line.ProviderReference, providerID)
			}
		}
	}

	return report
}

func listAllPayments(ctx context.Context, client *http.Client, apiURL, token string) ([]paymentView, error) {
	out := make([]paymentView, 0)
	cursor := ""
	for {
		path := "/v1/payments?limit=100"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		var page paymentsPageView
		if err := getJSON(ctx, client, apiURL+path, token, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

func fetchTimeline(ctx context.Context, client *http.Client, apiURL, token, paymentID string) (timelineView, error) {
	var timeline timelineView
	err := getJSON(ctx, client, apiURL+"/v1/payments/"+url.PathEscape(paymentID)+"/timeline", token, &timeline)
	return timeline, err
}

func fetchStatement(ctx context.Context, client *http.Client, providerURL, providerID string, from, to time.Time) ([]statementLineView, error) {
	query := url.Values{}
	query.Set("from", from.UTC().Format(time.RFC3339))
	query.Set("to", to.UTC().Format(time.RFC3339))
	endpoint := strings.TrimRight(providerURL, "/") + "/_simulator/" + url.PathEscape(providerID) + "/statements?" + query.Encode()
	var lines []statementLineView
	if err := getJSON(ctx, client, endpoint, "", &lines); err != nil {
		return nil, err
	}
	return lines, nil
}

func getJSON(ctx context.Context, client *http.Client, endpoint, token string, dst any) error {
	const maxRateLimitRetries = 10
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRateLimitRetries {
			wait := rateLimitRetryAfter(resp.Header.Get("Retry-After"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			return fmt.Errorf("GET %s: status %d body=%s", endpoint, resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(dst)
		_ = resp.Body.Close()
		if decodeErr != nil {
			return fmt.Errorf("decode %s: %w", endpoint, decodeErr)
		}
		return nil
	}
}

func rateLimitRetryAfter(header string) time.Duration {
	value := strings.TrimSpace(header)
	if value == "" {
		return time.Second
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 0 {
		return time.Second
	}
	wait := time.Duration(seconds) * time.Second
	if wait > 5*time.Second {
		return 5 * time.Second
	}
	return wait
}

// ValidateDestination rejects destinations that are not loopback, private
// networks, docker host aliases or single-label container names unless
// allowExternal is true.
func ValidateDestination(raw string, allowExternal bool) error {
	if allowExternal {
		return nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("destination is empty")
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return fmt.Errorf("invalid destination %q: %w", raw, err)
		}
		host := parsed.Hostname()
		if host == "" {
			return fmt.Errorf("destination %q has no host", raw)
		}
		if !isLocalHost(host) {
			return fmt.Errorf("destination %q is not local", raw)
		}
		return nil
	}
	host := trimmed
	if h, _, err := splitHostPortLoose(trimmed); err == nil {
		host = h
	}
	if !isLocalHost(host) {
		return fmt.Errorf("destination %q is not local", raw)
	}
	return nil
}

func splitHostPortLoose(raw string) (string, string, error) {
	idx := strings.LastIndex(raw, ":")
	if idx <= 0 {
		return raw, "", nil
	}
	return strings.Trim(raw[:idx], "[]"), raw[idx+1:], nil
}

func isLocalHost(host string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "" {
		return false
	}
	if host == "localhost" || host == "host.docker.internal" || host == "host-gateway" {
		return true
	}
	if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified()
	}
	return !strings.Contains(host, ".")
}
