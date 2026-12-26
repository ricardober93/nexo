package paymenthttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/httpserver"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

const (
	maxBodyBytes = 1 << 20
	minLimit     = 1
	maxLimit     = 100
)

// Handler exposes the payments use cases over HTTP.
type Handler struct {
	service      *application.PaymentService
	riskReader   application.RiskReader
	riskReviewer application.RiskReviewer
	logger       *slog.Logger
	presenter    Presenter
	authorizer   identityapplication.Authorizer
}

// NewHandler builds the HTTP handler.
func NewHandler(service *application.PaymentService, riskReader application.RiskReader, riskReviewer application.RiskReviewer, logger *slog.Logger, authorizer identityapplication.Authorizer) *Handler {
	return &Handler{
		service: service, riskReader: riskReader, riskReviewer: riskReviewer,
		logger: logger, presenter: Presenter{}, authorizer: authorizer,
	}
}

// Register adds the payment routes to the given router.
func (h *Handler) Register(r chi.Router) {
	r.Post("/payments", h.createPayment)
	r.Get("/payments", h.listPayments)
	r.Get("/payments/{id}", h.getPayment)
	r.Get("/payments/{id}/timeline", h.getPaymentTimeline)
	r.Post("/payments/{id}/authorize", h.authorizePayment)
	r.Post("/payments/{id}/risk-review", h.reviewRisk)
	r.Post("/payments/{id}/capture", h.capturePayment)
	r.Post("/payments/{id}/cancel", h.cancelPayment)
	r.Get("/payments/{id}/attempts", h.listAttempts)
	r.Post("/payments/{id}/refunds", h.refundPayment)
	r.Get("/payments/{id}/refunds", h.listRefunds)
	r.Get("/refunds/{id}", h.getRefund)
}

func (h *Handler) createPayment(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsWrite) {
		return
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey == "" {
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "Idempotency-Key header is required")
		return
	}

	var req createPaymentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, req.TenantID) {
		return
	}

	amount, err := domain.NewMoney(req.Amount.MinorUnits, req.Amount.Currency)
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	result, err := h.service.CreatePayment(r.Context(), application.CreatePaymentCommand{
		TenantID:       principal.TenantID,
		MerchantID:     req.MerchantID,
		Reference:      req.Reference,
		Amount:         amount,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.writePaymentResult(w, r, result, h.presenter.Created)
}

func (h *Handler) listPayments(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsRead) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}

	query := r.URL.Query()
	limit := 0
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < minLimit || parsed > maxLimit {
			writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "limit must be an integer between 1 and 100")
			return
		}
		limit = parsed
	}
	status := query.Get("status")
	if status != "" && !domain.PaymentStatus(status).IsValid() {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "status must be a valid payment status")
		return
	}
	createdFrom, ok := parseTimeQuery(w, r, query.Get("created_from"), "created_from")
	if !ok {
		return
	}
	createdTo, ok := parseTimeQuery(w, r, query.Get("created_to"), "created_to")
	if !ok {
		return
	}
	if createdFrom != nil && createdTo != nil && createdFrom.After(*createdTo) {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "created_from must not be after created_to")
		return
	}

	page, err := h.service.ListPayments(r.Context(), application.ListPaymentsQuery{
		TenantID:    principal.TenantID,
		Status:      status,
		MerchantID:  query.Get("merchant_id"),
		CreatedFrom: createdFrom,
		CreatedTo:   createdTo,
		Cursor:      query.Get("cursor"),
		Limit:       limit,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPaymentsPageResponse(page))
}

func parseTimeQuery(w http.ResponseWriter, r *http.Request, raw, name string) (*time.Time, bool) {
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", name+" must be an RFC 3339 timestamp")
		return nil, false
	}
	utc := parsed.UTC()
	return &utc, true
}

func (h *Handler) getPaymentTimeline(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsRead) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}
	timeline, err := h.service.GetPaymentTimeline(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPaymentTimelineResponse(timeline))
}

func (h *Handler) getPayment(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsRead) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}

	payment, err := h.service.GetPayment(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response := toPaymentResponse(payment)
	if h.riskReader != nil {
		risk, found, err := h.riskReader.LatestRisk(r.Context(), principal.TenantID, payment.ID)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		if found {
			response.Risk = toRiskAssessmentDTO(risk)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) reviewRisk(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopeRiskWrite) {
		return
	}
	var req riskReviewRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}
	if h.riskReviewer == nil {
		h.writeError(w, r, errors.New("risk reviewer is not configured"))
		return
	}
	if err := h.riskReviewer.ReviewRisk(r.Context(), application.RiskReviewCommand{
		TenantID: principal.TenantID, PaymentID: chi.URLParam(r, "id"),
		Actor: principal.Subject, Decision: req.Decision, Reason: req.Reason,
	}); err != nil {
		h.writeError(w, r, err)
		return
	}
	payment, err := h.service.GetPayment(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response := toPaymentResponse(payment)
	if h.riskReader != nil {
		risk, found, err := h.riskReader.LatestRisk(r.Context(), principal.TenantID, payment.ID)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		if found {
			response.Risk = toRiskAssessmentDTO(risk)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) authorizePayment(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsWrite) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey == "" {
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "Idempotency-Key header is required")
		return
	}

	result, err := h.service.AuthorizePayment(r.Context(), application.AuthorizePaymentCommand{
		TenantID:       principal.TenantID,
		PaymentID:      chi.URLParam(r, "id"),
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.writePaymentResult(w, r, result, h.presenter.Authorized)
}

// writePaymentResult renders a replayed snapshot, a 202 for an operation still
// in progress, or the live payment rendered by the presenter.
func (h *Handler) writePaymentResult(
	w http.ResponseWriter,
	r *http.Request,
	result application.PaymentResult,
	render func(domain.PaymentIntent) (application.StoredResponse, error),
) {
	if result.Replay != nil {
		if result.Replay.Status == http.StatusCreated && result.ResourceID != "" {
			w.Header().Set("Location", "/v1/payments/"+result.ResourceID)
		}
		writeStoredResponse(w, *result.Replay)
		return
	}
	if result.InProgress {
		principal, _ := auth.PrincipalFrom(r.Context())
		payment, err := h.service.GetPayment(r.Context(), principal.TenantID, result.ResourceID)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, toPaymentResponse(payment))
		return
	}

	response, err := render(result.Payment)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if response.Status == http.StatusCreated {
		w.Header().Set("Location", "/v1/payments/"+result.Payment.ID)
	}
	writeStoredResponse(w, response)
}

func writeStoredResponse(w http.ResponseWriter, response application.StoredResponse) {
	w.Header().Set("Content-Type", response.ContentType)
	w.WriteHeader(response.Status)
	_, _ = w.Write(response.Body)
}

func (h *Handler) capturePayment(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsWrite) {
		return
	}

	var req capturePaymentRequest
	if _, err := decodeOptionalJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, req.TenantID) {
		return
	}

	var amount *domain.Money
	if req.Amount != nil {
		parsed, err := domain.NewMoney(req.Amount.MinorUnits, req.Amount.Currency)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		amount = &parsed
	}

	payment, err := h.service.CapturePayment(r.Context(), application.CapturePaymentCommand{
		TenantID:  principal.TenantID,
		PaymentID: chi.URLParam(r, "id"),
		Amount:    amount,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, operationStatus(payment.Status), toPaymentResponse(payment))
}

func (h *Handler) cancelPayment(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsWrite) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}

	payment, err := h.service.CancelPayment(r.Context(), application.PaymentOperationCommand{
		TenantID:  principal.TenantID,
		PaymentID: chi.URLParam(r, "id"),
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, operationStatus(payment.Status), toPaymentResponse(payment))
}

func operationStatus(status domain.PaymentStatus) int {
	if status == domain.PaymentUnknown || status == domain.PaymentProcessing {
		return http.StatusAccepted
	}
	return http.StatusOK
}

func (h *Handler) listAttempts(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsRead) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}

	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < minLimit || parsed > maxLimit {
			writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "limit must be an integer between 1 and 100")
			return
		}
		limit = parsed
	}

	page, err := h.service.ListAttempts(r.Context(), application.ListAttemptsQuery{
		TenantID:  principal.TenantID,
		PaymentID: chi.URLParam(r, "id"),
		Cursor:    r.URL.Query().Get("cursor"),
		Limit:     limit,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAttemptsPageResponse(page))
}

func (h *Handler) refundPayment(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsWrite) {
		return
	}
	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey == "" {
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "Idempotency-Key header is required")
		return
	}
	var req refundPaymentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", err.Error())
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, req.TenantID) {
		return
	}
	amount, err := domain.NewMoney(req.Amount.MinorUnits, req.Amount.Currency)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	refund, err := h.service.RefundPayment(r.Context(), application.RefundPaymentCommand{
		TenantID:       principal.TenantID,
		PaymentID:      chi.URLParam(r, "id"),
		IdempotencyKey: idempotencyKey,
		Amount:         amount,
		Reason:         req.Reason,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	status := refundHTTPStatus(refund.Status)
	if status == http.StatusCreated {
		w.Header().Set("Location", "/v1/refunds/"+refund.ID)
	}
	writeJSON(w, status, toRefundResponse(refund))
}

func (h *Handler) getRefund(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsRead) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}
	refund, err := h.service.GetRefund(r.Context(), principal.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRefundResponse(refund))
}

func (h *Handler) listRefunds(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return
	}
	if !h.authorize(w, r, identitydomain.ScopePaymentsRead) {
		return
	}
	if h.rejectTenantOverride(w, r, principal.TenantID, "") {
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < minLimit || parsed > maxLimit {
			writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "limit must be an integer between 1 and 100")
			return
		}
		limit = parsed
	}
	page, err := h.service.ListRefunds(r.Context(), principal.TenantID, chi.URLParam(r, "id"), r.URL.Query().Get("cursor"), limit)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRefundsPageResponse(page))
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, application.ErrPaymentNotFound), errors.Is(err, application.ErrAttemptNotFound), errors.Is(err, application.ErrRefundNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "the requested resource does not exist")
	case errors.Is(err, application.ErrRefundConflict):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Refund conflict", err.Error())
	case errors.Is(err, application.ErrNoEligibleProvider):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "No eligible provider", err.Error())
	case errors.Is(err, application.ErrMerchantNotFound):
		writeProblem(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Validation failed", "merchant does not exist for this tenant")
	case errors.Is(err, application.ErrInvalidCursor):
		writeProblem(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "cursor is invalid")
	case errors.Is(err, application.ErrRiskValidation):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
	case errors.Is(err, application.ErrRiskReviewNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "Resource not found", "risk review not found")
	case errors.Is(err, application.ErrRiskReviewConflict):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Risk review conflict", "the risk review is already resolved")
	case errors.Is(err, application.ErrIdempotencyKeyRequired):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "Idempotency-Key header is required")
	case errors.Is(err, application.ErrInvalidIdempotencyKey):
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", err.Error())
	case errors.Is(err, application.ErrIdempotencyConflict):
		writeProblem(w, r, http.StatusConflict, "IDEMPOTENCY_KEY_REUSED", "Idempotency key reused", "the same Idempotency-Key was already used with a different payload")
	case errors.Is(err, application.ErrVersionConflict):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Concurrent modification", "the resource was modified concurrently")
	case errors.Is(err, domain.ErrInvalidTransition):
		writeProblem(w, r, http.StatusConflict, "STATE_CONFLICT", "Invalid state transition", err.Error())
	case errors.Is(err, domain.ErrInvalidArgument),
		errors.Is(err, domain.ErrInvalidAmount),
		errors.Is(err, domain.ErrUnsupportedCurrency),
		errors.Is(err, domain.ErrCurrencyMismatch),
		errors.Is(err, domain.ErrAmountOverflow),
		errors.Is(err, domain.ErrInsufficientAmount),
		errors.Is(err, domain.ErrInvalidAttemptResult):
		writeProblem(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Validation failed", err.Error())
	default:
		h.logger.Error("unhandled_error",
			"request_id", httpserver.RequestIDFrom(r.Context()),
			"error", err,
		)
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", "an unexpected error occurred")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	problem.Write(w, r, problem.Problem{
		Status: status,
		Code:   code,
		Title:  title,
		Detail: detail,
	})
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, action identitydomain.Scope) bool {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, r)
		return false
	}
	if h.authorizer == nil || h.authorizer.Allow(principal, string(action)) != nil {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "Forbidden", "the authenticated principal is not allowed to perform this action")
		return false
	}
	return true
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", "missing or invalid credentials")
}

// rejectTenantOverride refuses requests that try to select a tenant through
// the body or query string. The scope always comes from the authenticated
// principal.
func (h *Handler) rejectTenantOverride(w http.ResponseWriter, r *http.Request, principalTenantID, bodyTenantID string) bool {
	if bodyTenantID != "" && bodyTenantID != principalTenantID {
		writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "tenant_id does not match the authenticated tenant")
		return true
	}
	for _, value := range r.URL.Query()["tenant_id"] {
		if value != "" && value != principalTenantID {
			writeProblem(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Validation failed", "tenant_id does not match the authenticated tenant")
			return true
		}
	}
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	decoded, err := decodeOptionalJSON(w, r, dst)
	if err != nil {
		return err
	}
	if !decoded {
		return errors.New("request body is required")
	}
	return nil
}

// decodeOptionalJSON decodes a JSON object when a body is present. It returns
// false when the body is empty.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) (bool, error) {
	if r.Body == nil {
		return false, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return false, fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return false, errors.New("request body must contain a single JSON object")
	}
	return true, nil
}
