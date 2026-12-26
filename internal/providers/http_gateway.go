package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	defaultHTTPTimeout = 5 * time.Second
	maxResponseBytes   = 1 << 20
)

// HTTPGateway implements Gateway and StatementClient over the provider
// simulator HTTP contract.
type HTTPGateway struct {
	providerID string
	baseURL    string
	timeout    time.Duration
	client     *http.Client
}

// NewHTTPGateway builds a gateway bound to one configured provider.
func NewHTTPGateway(cfg ProviderConfig) (*HTTPGateway, error) {
	if strings.TrimSpace(cfg.ID) == "" {
		return nil, errors.New("providers: provider id is required")
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	if cfg.TimeoutMS < 0 {
		return nil, fmt.Errorf("providers: %s has invalid timeout_ms %d", cfg.ID, cfg.TimeoutMS)
	}
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if cfg.TimeoutMS == 0 {
		timeout = defaultHTTPTimeout
	}
	return &HTTPGateway{
		providerID: cfg.ID,
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		timeout:    timeout,
		client:     &http.Client{},
	}, nil
}

type amountDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type operationRequestDTO struct {
	IdempotencyKey string     `json:"idempotency_key"`
	PaymentID      string     `json:"payment_id"`
	Reference      string     `json:"reference,omitempty"`
	RefundID       string     `json:"refund_id,omitempty"`
	Amount         *amountDTO `json:"amount,omitempty"`
}

type operationResponseDTO struct {
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference"`
	FailureClass      string    `json:"failure_class"`
	Amount            amountDTO `json:"amount"`
	OccurredAt        time.Time `json:"occurred_at"`
}

type errorResponseDTO struct {
	Status     int    `json:"status"`
	Code       string `json:"code"`
	Detail     string `json:"detail"`
	ErrorClass string `json:"error_class"`
}

type statementLineDTO struct {
	ProviderReference string    `json:"provider_reference"`
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	Amount            int64     `json:"amount"`
	Currency          string    `json:"currency"`
	OccurredAt        time.Time `json:"occurred_at"`
}

// Authorize implements Gateway.
func (g *HTTPGateway) Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error) {
	if err := g.checkProvider(req.ProviderID); err != nil {
		return OperationResult{}, err
	}
	return g.execute(ctx, "authorize", operationRequestDTO{
		IdempotencyKey: req.IdempotencyKey,
		PaymentID:      req.PaymentID,
		Reference:      req.Reference,
		Amount:         &amountDTO{MinorUnits: req.Amount.MinorUnits, Currency: req.Amount.Currency},
	})
}

// Capture implements Gateway.
func (g *HTTPGateway) Capture(ctx context.Context, req CaptureRequest) (OperationResult, error) {
	if err := g.checkProvider(req.ProviderID); err != nil {
		return OperationResult{}, err
	}
	return g.execute(ctx, "capture", operationRequestDTO{
		IdempotencyKey: req.IdempotencyKey,
		PaymentID:      req.PaymentID,
		Amount:         &amountDTO{MinorUnits: req.Amount.MinorUnits, Currency: req.Amount.Currency},
	})
}

// Cancel implements Gateway.
func (g *HTTPGateway) Cancel(ctx context.Context, req CancelRequest) (OperationResult, error) {
	if err := g.checkProvider(req.ProviderID); err != nil {
		return OperationResult{}, err
	}
	return g.execute(ctx, "cancel", operationRequestDTO{
		IdempotencyKey: req.IdempotencyKey,
		PaymentID:      req.PaymentID,
	})
}

// Refund implements Gateway.
func (g *HTTPGateway) Refund(ctx context.Context, req RefundRequest) (OperationResult, error) {
	if err := g.checkProvider(req.ProviderID); err != nil {
		return OperationResult{}, err
	}
	return g.execute(ctx, "refund", operationRequestDTO{
		IdempotencyKey: req.IdempotencyKey,
		PaymentID:      req.PaymentID,
		RefundID:       req.RefundID,
		Amount:         &amountDTO{MinorUnits: req.Amount.MinorUnits, Currency: req.Amount.Currency},
	})
}

// GetStatus implements Gateway. A provider 404 OPERATION_NOT_FOUND is mapped to
// OperationResult{Status: StatusNotFound} instead of an error.
func (g *HTTPGateway) GetStatus(ctx context.Context, req StatusRequest) (OperationResult, error) {
	if err := g.checkProvider(req.ProviderID); err != nil {
		return OperationResult{}, err
	}
	if req.IdempotencyKey == "" {
		return OperationResult{}, &Error{Class: ErrorClassNoEffect, Code: "INVALID_REQUEST", Message: "idempotency key is required"}
	}
	status, body, err := g.do(ctx, http.MethodGet, g.providerPath()+"/operations/"+url.PathEscape(req.IdempotencyKey), nil)
	if err != nil {
		return OperationResult{}, err
	}
	if status == http.StatusNotFound {
		var problem errorResponseDTO
		if json.Unmarshal(body, &problem) == nil && problem.Code == "OPERATION_NOT_FOUND" {
			return OperationResult{Status: StatusNotFound}, nil
		}
	}
	if status != http.StatusOK {
		return OperationResult{}, g.mapHTTPError(status, body)
	}
	var resp operationResponseDTO
	if err := json.Unmarshal(body, &resp); err != nil {
		return OperationResult{}, invalidResponse("decode status response", err)
	}
	result, err := toOperationResult(resp)
	if err != nil {
		return OperationResult{}, err
	}
	return result, nil
}

// Capabilities implements Gateway.
func (g *HTTPGateway) Capabilities(ctx context.Context) (Capabilities, error) {
	status, body, err := g.do(ctx, http.MethodGet, g.providerPath()+"/capabilities", nil)
	if err != nil {
		return Capabilities{}, err
	}
	if status != http.StatusOK {
		return Capabilities{}, g.mapHTTPError(status, body)
	}
	var caps Capabilities
	if err := json.Unmarshal(body, &caps); err != nil {
		return Capabilities{}, invalidResponse("decode capabilities", err)
	}
	if caps.ProviderID == "" {
		caps.ProviderID = g.providerID
	}
	return caps, nil
}

// Statement implements StatementClient.
func (g *HTTPGateway) Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error) {
	if err := g.checkProvider(providerID); err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("from", from.UTC().Format(time.RFC3339Nano))
	query.Set("to", to.UTC().Format(time.RFC3339Nano))
	status, body, err := g.do(ctx, http.MethodGet, g.providerPath()+"/statements?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, g.mapHTTPError(status, body)
	}
	var dtos []statementLineDTO
	if err := json.Unmarshal(body, &dtos); err != nil {
		return nil, invalidResponse("decode statement", err)
	}
	lines := make([]StatementLine, 0, len(dtos))
	for _, dto := range dtos {
		lines = append(lines, StatementLine{
			ProviderReference: dto.ProviderReference,
			IdempotencyKey:    dto.IdempotencyKey,
			Operation:         dto.Operation,
			Status:            dto.Status,
			Currency:          dto.Currency,
			AmountMinor:       dto.Amount,
			OccurredAt:        dto.OccurredAt,
		})
	}
	return lines, nil
}

func (g *HTTPGateway) execute(ctx context.Context, operation string, payload operationRequestDTO) (OperationResult, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return OperationResult{}, &Error{Class: ErrorClassNoEffect, Code: "INVALID_REQUEST", Message: fmt.Sprintf("encode request: %v", err)}
	}
	status, body, err := g.do(ctx, http.MethodPost, g.providerPath()+"/operations/"+operation, raw)
	if err != nil {
		return OperationResult{}, err
	}
	if status != http.StatusOK {
		return OperationResult{}, g.mapHTTPError(status, body)
	}
	var resp operationResponseDTO
	if err := json.Unmarshal(body, &resp); err != nil {
		return OperationResult{}, invalidResponse("decode operation response", err)
	}
	return toOperationResult(resp)
}

func (g *HTTPGateway) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	reqCtx := ctx
	if g.timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, g.timeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, g.baseURL+path, reader)
	if err != nil {
		return 0, nil, &Error{Class: ErrorClassNoEffect, Code: "INVALID_REQUEST", Message: err.Error()}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := g.client.Do(req)
	if err != nil {
		return 0, nil, classifyTransportError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, &Error{Class: ErrorClassUnknownOutcome, Code: "READ_RESPONSE", Message: err.Error()}
	}
	if len(raw) > maxResponseBytes {
		return 0, nil, &Error{Class: ErrorClassUnknownOutcome, Code: "RESPONSE_TOO_LARGE", Message: "provider response exceeds limit"}
	}
	return resp.StatusCode, raw, nil
}

func (g *HTTPGateway) checkProvider(providerID string) error {
	if providerID == "" || providerID == g.providerID {
		return nil
	}
	return &Error{
		Class:   ErrorClassNoEffect,
		Code:    "PROVIDER_MISMATCH",
		Message: fmt.Sprintf("gateway is bound to %s, got %s", g.providerID, providerID),
	}
}

func (g *HTTPGateway) providerPath() string {
	return "/_simulator/" + url.PathEscape(g.providerID)
}

func (g *HTTPGateway) mapHTTPError(status int, body []byte) *Error {
	var problem errorResponseDTO
	_ = json.Unmarshal(body, &problem)
	code := problem.Code
	if code == "" {
		code = fmt.Sprintf("HTTP_%d", status)
	}
	message := problem.Detail
	if message == "" {
		message = http.StatusText(status)
	}
	class := ErrorClass(problem.ErrorClass)
	if !isValidErrorClass(class) {
		class = defaultErrorClassForStatus(status)
	}
	return &Error{Class: class, Code: code, Message: message}
}

func classifyTransportError(parent context.Context, err error) *Error {
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return &Error{Class: ErrorClassNoEffect, Code: "DIAL_ERROR", Message: err.Error()}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return &Error{Class: ErrorClassNoEffect, Code: "CONNECTION_REFUSED", Message: err.Error()}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Class: ErrorClassUnknownOutcome, Code: "TIMEOUT", Message: err.Error()}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Class: ErrorClassUnknownOutcome, Code: "TIMEOUT", Message: err.Error()}
	}
	if errors.Is(err, context.Canceled) || parent.Err() != nil {
		return &Error{Class: ErrorClassUnknownOutcome, Code: "CONTEXT_DONE", Message: err.Error()}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &Error{Class: ErrorClassUnknownOutcome, Code: "EMPTY_RESPONSE", Message: err.Error()}
	}
	return &Error{Class: ErrorClassUnknownOutcome, Code: "TRANSPORT_ERROR", Message: err.Error()}
}

func defaultErrorClassForStatus(status int) ErrorClass {
	switch {
	case status == http.StatusServiceUnavailable:
		return ErrorClassNoEffect
	case status >= 400 && status < 500:
		return ErrorClassDefinitiveFailure
	default:
		return ErrorClassUnknownOutcome
	}
}

func isValidErrorClass(class ErrorClass) bool {
	switch class {
	case ErrorClassNoEffect, ErrorClassDefinitiveFailure, ErrorClassUnknownOutcome:
		return true
	default:
		return false
	}
}

func toOperationResult(resp operationResponseDTO) (OperationResult, error) {
	switch resp.Status {
	case StatusSucceeded, StatusFailed, StatusUnknown:
		return OperationResult{
			Status:            resp.Status,
			ProviderReference: resp.ProviderReference,
			FailureClass:      resp.FailureClass,
		}, nil
	default:
		return OperationResult{}, &Error{
			Class:   ErrorClassUnknownOutcome,
			Code:    "INVALID_RESPONSE",
			Message: fmt.Sprintf("provider returned unsupported status %q", resp.Status),
		}
	}
}

func invalidResponse(context string, err error) *Error {
	return &Error{
		Class:   ErrorClassUnknownOutcome,
		Code:    "INVALID_RESPONSE",
		Message: fmt.Sprintf("%s: %v", context, err),
	}
}

var (
	_ Gateway         = (*HTTPGateway)(nil)
	_ StatementClient = (*HTTPGateway)(nil)
)
