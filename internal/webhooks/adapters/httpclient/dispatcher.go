// Package httpclient implements the signed webhook HTTP dispatcher with SSRF
// hardening.
package httpclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/ricardober93/nexo/internal/webhooks/domain"
)

const maxResponseBytes = 1 << 16

// Dispatcher sends signed webhook requests to a validated IP.
type Dispatcher struct{}

// New builds a dispatcher with no redirects, validated-IP dialing and bounded
// response reads.
func New() *Dispatcher { return &Dispatcher{} }

// Send performs one signed POST.
func (d *Dispatcher) Send(ctx context.Context, target domain.ResolvedTarget, req domain.DeliveryRequest) domain.DispatchResult {
	address := net.JoinHostPort(target.IP.String(), target.Port)
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			return dialer.DialContext(ctx, network, address)
		},
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: target.URL.Hostname()},
	}
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL.String(), bytes.NewReader(req.Payload))
	if err != nil {
		return domain.DispatchResult{Err: err}
	}
	httpReq.Host = target.URL.Host
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "nexo-webhooks/1.0")
	httpReq.Header.Set("Nexo-Event-Id", req.EventID)
	httpReq.Header.Set("Nexo-Event-Type", req.EventType)
	httpReq.Header.Set("Nexo-Timestamp", fmt.Sprintf("%d", req.Timestamp))
	httpReq.Header.Set("Nexo-Signature", fmt.Sprintf("t=%d,v1=%s", req.Signature.Timestamp, req.Signature.V1))
	resp, err := client.Do(httpReq)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return domain.DispatchResult{Err: fmt.Errorf("webhook request failed: %w", urlErr.Err)}
		}
		return domain.DispatchResult{Err: errors.New("webhook request failed")}
	}
	defer func() { _ = resp.Body.Close() }()
	written, copyErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes+1))
	if copyErr != nil {
		return domain.DispatchResult{StatusCode: resp.StatusCode, Err: copyErr}
	}
	if written > maxResponseBytes {
		return domain.DispatchResult{StatusCode: resp.StatusCode, Err: fmt.Errorf("webhook response exceeds %d bytes", maxResponseBytes)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.DispatchResult{StatusCode: resp.StatusCode, Err: fmt.Errorf("webhook receiver returned %d", resp.StatusCode)}
	}
	return domain.DispatchResult{StatusCode: resp.StatusCode}
}
