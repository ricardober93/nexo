package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/providers"
)

const maxBodyBytes = 1 << 20

// HTTPHandler exposes the simulator HTTP contract.
type HTTPHandler struct {
	service *Service
}

// NewHTTPHandler builds the simulator router.
func NewHTTPHandler(service *Service, logger *slog.Logger) http.Handler {
	h := &HTTPHandler{service: service}
	r := chi.NewRouter()
	r.Use(httpserver.RequestID)
	r.Use(httpserver.Recover(logger))

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := h.service.Ready(ctx); err != nil {
			writeErrorResponse(w, http.StatusServiceUnavailable, "NOT_READY", string(providers.ErrorClassNoEffect), "database is not reachable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

	r.Route("/_simulator/{provider}", func(r chi.Router) {
		r.Post("/operations/authorize", h.execute(OperationAuthorize))
		r.Post("/operations/capture", h.execute(OperationCapture))
		r.Post("/operations/cancel", h.execute(OperationCancel))
		r.Post("/operations/refund", h.execute(OperationRefund))
		r.Get("/operations/{idempotency_key}", h.getOperation)
		r.Get("/capabilities", h.capabilities)
		r.Post("/faults", h.setFault)
		r.Delete("/faults/{operation}", h.clearFault)
		r.Get("/statements", h.statement)
	})
	return r
}

type amountDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type operationRequest struct {
	IdempotencyKey string     `json:"idempotency_key"`
	PaymentID      string     `json:"payment_id"`
	Reference      string     `json:"reference"`
	RefundID       string     `json:"refund_id"`
	Amount         *amountDTO `json:"amount"`
}

type operationResponse struct {
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference"`
	FailureClass      string    `json:"failure_class"`
	Amount            amountDTO `json:"amount"`
	OccurredAt        time.Time `json:"occurred_at"`
}

type capabilitiesResponse struct {
	ProviderID     string   `json:"provider_id"`
	Currencies     []string `json:"currencies"`
	Operations     []string `json:"operations"`
	MinAmountMinor int64    `json:"min_amount_minor"`
	MaxAmountMinor int64    `json:"max_amount_minor"`
	CostFixedMinor int64    `json:"cost_fixed_minor"`
	CostBps        int64    `json:"cost_bps"`
}

type faultRequest struct {
	Operation string `json:"operation"`
	Mode      string `json:"mode"`
	Remaining int    `json:"remaining"`
	LatencyMS int    `json:"latency_ms"`
}

type faultResponse struct {
	ProviderID string `json:"provider_id"`
	Operation  string `json:"operation"`
	Mode       string `json:"mode"`
	Remaining  int    `json:"remaining"`
	LatencyMS  int    `json:"latency_ms"`
}

type statementLineResponse struct {
	ProviderReference string    `json:"provider_reference"`
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	Amount            int64     `json:"amount"`
	Currency          string    `json:"currency"`
	OccurredAt        time.Time `json:"occurred_at"`
}

type errorResponse struct {
	Type       string `json:"type"`
	Title      string `json:"title"`
	Status     int    `json:"status"`
	Detail     string `json:"detail"`
	Code       string `json:"code"`
	ErrorClass string `json:"error_class"`
}

func (h *HTTPHandler) execute(operation Operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req operationRequest
		if err := decodeJSON(w, r, &req); err != nil {
			h.writeError(w, r, err)
			return
		}
		if operation != OperationCancel && req.Amount == nil {
			h.writeError(w, r, fmt.Errorf("%w: amount is required", ErrInvalidRequest))
			return
		}
		var amount providers.Amount
		if req.Amount != nil {
			amount = providers.Amount{MinorUnits: req.Amount.MinorUnits, Currency: req.Amount.Currency}
		}
		execution, err := h.service.Execute(r.Context(), Request{
			ProviderID:     chi.URLParam(r, "provider"),
			IdempotencyKey: req.IdempotencyKey,
			Operation:      operation,
			PaymentID:      req.PaymentID,
			Reference:      req.Reference,
			RefundID:       req.RefundID,
			Amount:         amount,
		})
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		if execution.DropResponse {
			dropResponse(w)
			return
		}
		writeJSON(w, http.StatusOK, toOperationResponse(execution.Record))
	}
}

func (h *HTTPHandler) getOperation(w http.ResponseWriter, r *http.Request) {
	record, err := h.service.GetOperation(r.Context(), chi.URLParam(r, "provider"), chi.URLParam(r, "idempotency_key"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toOperationResponse(record))
}

func (h *HTTPHandler) capabilities(w http.ResponseWriter, r *http.Request) {
	caps, err := h.service.Capabilities(r.Context(), chi.URLParam(r, "provider"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, capabilitiesResponse{
		ProviderID:     caps.ProviderID,
		Currencies:     caps.Currencies,
		Operations:     caps.Operations,
		MinAmountMinor: caps.MinAmountMinor,
		MaxAmountMinor: caps.MaxAmountMinor,
		CostFixedMinor: caps.CostFixedMinor,
		CostBps:        caps.CostBps,
	})
}

func (h *HTTPHandler) setFault(w http.ResponseWriter, r *http.Request) {
	var req faultRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, err)
		return
	}
	fault, err := h.service.SetFault(
		r.Context(),
		chi.URLParam(r, "provider"),
		Operation(req.Operation),
		FaultMode(req.Mode),
		req.Remaining,
		req.LatencyMS,
	)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, faultResponse{
		ProviderID: fault.ProviderID,
		Operation:  string(fault.Operation),
		Mode:       string(fault.Mode),
		Remaining:  fault.Remaining,
		LatencyMS:  fault.LatencyMS,
	})
}

func (h *HTTPHandler) clearFault(w http.ResponseWriter, r *http.Request) {
	if err := h.service.ClearFault(r.Context(), chi.URLParam(r, "provider"), Operation(chi.URLParam(r, "operation"))); err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}

func (h *HTTPHandler) statement(w http.ResponseWriter, r *http.Request) {
	from, err := parsePeriodParam(r, "from")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	to, err := parsePeriodParam(r, "to")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	lines, err := h.service.Statement(r.Context(), chi.URLParam(r, "provider"), from, to)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out := make([]statementLineResponse, 0, len(lines))
	for _, line := range lines {
		out = append(out, statementLineResponse{
			ProviderReference: line.ProviderReference,
			IdempotencyKey:    line.IdempotencyKey,
			Operation:         string(line.Operation),
			Status:            line.Status,
			Amount:            line.AmountMinor,
			Currency:          line.Currency,
			OccurredAt:        line.OccurredAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func parsePeriodParam(r *http.Request, name string) (time.Time, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return time.Time{}, fmt.Errorf("%w: %s is required", ErrInvalidRequest, name)
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s must be RFC3339", ErrInvalidRequest, name)
	}
	return parsed.UTC(), nil
}

func toOperationResponse(record OperationRecord) operationResponse {
	return operationResponse{
		IdempotencyKey:    record.IdempotencyKey,
		Operation:         string(record.Operation),
		Status:            record.Status,
		ProviderReference: record.ProviderReference,
		FailureClass:      record.FailureClass,
		Amount: amountDTO{
			MinorUnits: record.Amount.MinorUnits,
			Currency:   record.Amount.Currency,
		},
		OccurredAt: record.CreatedAt,
	}
}

func (h *HTTPHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	code := "INTERNAL_ERROR"
	errorClass := string(providers.ErrorClassUnknownOutcome)
	switch {
	case errors.Is(err, ErrUnknownProvider):
		status, code, errorClass = http.StatusNotFound, "PROVIDER_NOT_FOUND", string(providers.ErrorClassNoEffect)
	case errors.Is(err, ErrOperationNotFound):
		status, code, errorClass = http.StatusNotFound, "OPERATION_NOT_FOUND", string(providers.ErrorClassNoEffect)
	case errors.Is(err, ErrIdempotencyConflict):
		status, code, errorClass = http.StatusConflict, "IDEMPOTENCY_CONFLICT", string(providers.ErrorClassDefinitiveFailure)
	case errors.Is(err, ErrUnavailable):
		status, code, errorClass = http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", string(providers.ErrorClassNoEffect)
	case errors.Is(err, ErrUnsupportedOperation):
		status, code, errorClass = http.StatusUnprocessableEntity, "UNSUPPORTED_OPERATION", string(providers.ErrorClassDefinitiveFailure)
	case errors.Is(err, ErrUnknownOperation), errors.Is(err, ErrInvalidFault), errors.Is(err, ErrInvalidRequest):
		status, code, errorClass = http.StatusBadRequest, "INVALID_REQUEST", string(providers.ErrorClassNoEffect)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		status, code, errorClass = http.StatusServiceUnavailable, "REQUEST_CANCELLED", string(providers.ErrorClassNoEffect)
	default:
		slog.ErrorContext(r.Context(), "simulator_unhandled_error", "error", err)
	}
	writeErrorResponse(w, status, code, errorClass, err.Error())
}

func writeErrorResponse(w http.ResponseWriter, status int, code, errorClass, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorResponse{
		Type:       "https://nexo.dev/problems/" + strings.ToLower(strings.ReplaceAll(code, "_", "-")),
		Title:      http.StatusText(status),
		Status:     status,
		Detail:     detail,
		Code:       code,
		ErrorClass: errorClass,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return fmt.Errorf("%w: request body is required", ErrInvalidRequest)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: request body is required", ErrInvalidRequest)
		}
		return fmt.Errorf("%w: invalid JSON body: %w", ErrInvalidRequest, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: request body must contain a single JSON object", ErrInvalidRequest)
	}
	return nil
}

func dropResponse(w http.ResponseWriter) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		writeErrorResponse(w, http.StatusBadGateway, "RESPONSE_DROPPED", string(providers.ErrorClassUnknownOutcome), "response dropped after processing")
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		writeErrorResponse(w, http.StatusBadGateway, "RESPONSE_DROPPED", string(providers.ErrorClassUnknownOutcome), "response dropped after processing")
		return
	}
	_ = conn.Close()
}
