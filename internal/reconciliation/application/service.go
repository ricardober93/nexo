package application

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/reconciliation/domain"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// Dependencies groups the collaborators of ReconciliationService.
type Dependencies struct {
	Runs          RunRepository
	Discrepancies DiscrepancyRepository
	ExternalOps   ExternalOperationRepository
	InternalOps   InternalOperationsSource
	Statements    StatementSource
	Resolver      PaymentResolver
	Audit         AuditRecorder
	UnitOfWork    UnitOfWork
	Clock         Clock
	IDs           IDGenerator
}

// ReconciliationService implements the reconciliation use cases.
type ReconciliationService struct {
	runs          RunRepository
	discrepancies DiscrepancyRepository
	externalOps   ExternalOperationRepository
	internalOps   InternalOperationsSource
	statements    StatementSource
	resolver      PaymentResolver
	audit         AuditRecorder
	uow           UnitOfWork
	clock         Clock
	ids           IDGenerator
}

// NewReconciliationService validates dependencies and builds the service.
func NewReconciliationService(deps Dependencies) (*ReconciliationService, error) {
	if deps.Runs == nil || deps.Discrepancies == nil || deps.ExternalOps == nil ||
		deps.InternalOps == nil || deps.Statements == nil || deps.Resolver == nil ||
		deps.Audit == nil || deps.UnitOfWork == nil || deps.Clock == nil || deps.IDs == nil {
		return nil, errors.New("reconciliation service: missing dependency")
	}
	return &ReconciliationService{
		runs:          deps.Runs,
		discrepancies: deps.Discrepancies,
		externalOps:   deps.ExternalOps,
		internalOps:   deps.InternalOps,
		statements:    deps.Statements,
		resolver:      deps.Resolver,
		audit:         deps.Audit,
		uow:           deps.UnitOfWork,
		clock:         deps.Clock,
		ids:           deps.IDs,
	}, nil
}

// StartRunCommand requests an asynchronous reconciliation run.
type StartRunCommand struct {
	TenantID    string
	ProviderID  string
	PeriodStart time.Time
	PeriodEnd   time.Time
}

// StartRun validates and persists a PENDING reconciliation run.
func (s *ReconciliationService) StartRun(ctx context.Context, cmd StartRunCommand) (domain.Run, error) {
	if err := domain.ValidateRun(cmd.TenantID, cmd.ProviderID, cmd.PeriodStart, cmd.PeriodEnd); err != nil {
		return domain.Run{}, fmt.Errorf("%w: %w", domain.ErrInvalidArgument, err)
	}
	now := s.clock.Now().UTC()
	run := domain.Run{
		ID:          s.ids.NewID("rec"),
		TenantID:    cmd.TenantID,
		ProviderID:  strings.TrimSpace(cmd.ProviderID),
		PeriodStart: cmd.PeriodStart.UTC(),
		PeriodEnd:   cmd.PeriodEnd.UTC(),
		Status:      domain.RunPending,
		CreatedAt:   now,
	}
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		return s.runs.CreateRun(ctx, run)
	})
	if err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

// GetRun returns a run scoped to its tenant.
func (s *ReconciliationService) GetRun(ctx context.Context, tenantID, runID string) (domain.Run, error) {
	if tenantID == "" || runID == "" {
		return domain.Run{}, fmt.Errorf("%w: tenant and run are required", domain.ErrInvalidArgument)
	}
	var run domain.Run
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		run, getErr = s.runs.GetRun(ctx, tenantID, runID)
		return getErr
	})
	if err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

// ListRunsQuery filters a page of reconciliation runs.
type ListRunsQuery struct {
	TenantID   string
	ProviderID string
	Status     string
	From       *time.Time
	To         *time.Time
	Cursor     string
	Limit      int
}

// ListRuns returns a filtered, tenant-scoped page of runs.
func (s *ReconciliationService) ListRuns(ctx context.Context, q ListRunsQuery) (Page[domain.Run], error) {
	if q.TenantID == "" {
		return Page[domain.Run]{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	var after *RunCursor
	if q.Cursor != "" {
		cursor, err := decodeRunCursor(q.Cursor)
		if err != nil {
			return Page[domain.Run]{}, err
		}
		after = &cursor
	}
	var rows []domain.Run
	err := s.uow.WithinTenantTx(ctx, q.TenantID, func(ctx context.Context) error {
		var listErr error
		rows, listErr = s.runs.ListRuns(ctx, q.TenantID, RunFilter{
			ProviderID: q.ProviderID,
			Status:     strings.ToUpper(strings.TrimSpace(q.Status)),
			From:       q.From,
			To:         q.To,
		}, after, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.Run]{}, err
	}
	page := Page[domain.Run]{Data: rows}
	if len(rows) > limit {
		page.Data = rows[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodeRunCursor(RunCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.Run{}
	}
	return page, nil
}

// ListDiscrepanciesQuery filters a page of discrepancies.
type ListDiscrepanciesQuery struct {
	TenantID   string
	RunID      string
	ProviderID string
	Type       string
	Status     string
	From       *time.Time
	To         *time.Time
	Cursor     string
	Limit      int
}

// ListDiscrepancies returns a filtered, tenant-scoped page of discrepancies.
func (s *ReconciliationService) ListDiscrepancies(ctx context.Context, q ListDiscrepanciesQuery) (Page[domain.Discrepancy], error) {
	if q.TenantID == "" {
		return Page[domain.Discrepancy]{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	var after *DiscrepancyCursor
	if q.Cursor != "" {
		cursor, err := decodeCursor(q.Cursor)
		if err != nil {
			return Page[domain.Discrepancy]{}, err
		}
		after = &cursor
	}
	var rows []domain.Discrepancy
	err := s.uow.WithinTenantTx(ctx, q.TenantID, func(ctx context.Context) error {
		var listErr error
		rows, listErr = s.discrepancies.ListDiscrepancies(ctx, q.TenantID, DiscrepancyFilter{
			RunID:      q.RunID,
			ProviderID: q.ProviderID,
			Type:       strings.ToUpper(strings.TrimSpace(q.Type)),
			Status:     strings.ToUpper(strings.TrimSpace(q.Status)),
			From:       q.From,
			To:         q.To,
		}, after, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.Discrepancy]{}, err
	}
	page := Page[domain.Discrepancy]{Data: rows}
	if len(rows) > limit {
		page.Data = rows[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodeCursor(DiscrepancyCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.Discrepancy{}
	}
	return page, nil
}

// ExecuteRun executes a PENDING or claimed RUNNING run. Provider statements
// are fetched outside the transaction and persisted as a snapshot before
// comparing and classifying discrepancies.
func (s *ReconciliationService) ExecuteRun(ctx context.Context, tenantID, runID string) error {
	if tenantID == "" || runID == "" {
		return fmt.Errorf("%w: tenant and run are required", domain.ErrInvalidArgument)
	}
	var run domain.Run
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		run, getErr = s.runs.GetRun(ctx, tenantID, runID)
		if getErr != nil {
			return getErr
		}
		if run.Status == domain.RunCompleted {
			return nil
		}
		if run.Status == domain.RunPending {
			now := s.clock.Now().UTC()
			run.Status = domain.RunRunning
			run.StartedAt = &now
			return s.runs.UpdateRun(ctx, run)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if run.Status == domain.RunCompleted {
		return nil
	}
	return s.execute(ctx, run)
}

// ReconciliationReport summarizes one worker pass over pending runs.
type ReconciliationReport struct {
	Scanned   int
	Completed int
	Failed    int
}

// ExecutePending claims PENDING runs and executes each one.
func (s *ReconciliationService) ExecutePending(ctx context.Context, limit int) (ReconciliationReport, error) {
	if limit <= 0 {
		limit = defaultPageLimit
	}
	now := s.clock.Now().UTC()
	runs, err := s.runs.ClaimPendingRuns(ctx, limit, now)
	if err != nil {
		return ReconciliationReport{}, fmt.Errorf("claim pending reconciliation runs: %w", err)
	}
	report := ReconciliationReport{Scanned: len(runs)}
	var errs []error
	for _, run := range runs {
		if err := s.execute(ctx, run); err != nil {
			report.Failed++
			errs = append(errs, fmt.Errorf("execute reconciliation run %s: %w", run.ID, err))
			continue
		}
		report.Completed++
	}
	return report, errors.Join(errs...)
}

func (s *ReconciliationService) execute(ctx context.Context, run domain.Run) error {
	external, err := s.statements.Statement(ctx, run.ProviderID, run.PeriodStart, run.PeriodEnd)
	if err != nil {
		s.failRun(ctx, run, fmt.Sprintf("fetch provider statement: %v", err))
		return fmt.Errorf("fetch provider statement: %w", err)
	}
	for i := range external {
		if external[i].ProviderID == "" {
			external[i].ProviderID = run.ProviderID
		}
	}

	now := s.clock.Now().UTC()
	err = s.uow.WithinTenantTx(ctx, run.TenantID, func(ctx context.Context) error {
		if err := s.externalOps.SaveExternalOperations(ctx, run.TenantID, run.ID, external); err != nil {
			return err
		}
		internal, err := s.internalOps.ListInternalOperations(ctx, run.TenantID, run.ProviderID, run.PeriodStart, run.PeriodEnd)
		if err != nil {
			return err
		}
		discrepancies := domain.Compare(run.ProviderID, internal, external)
		for i := range discrepancies {
			discrepancies[i].ID = s.ids.NewID("rdis")
			discrepancies[i].TenantID = run.TenantID
			discrepancies[i].RunID = run.ID
			discrepancies[i].CreatedAt = now
		}
		if err := s.discrepancies.InsertDiscrepancies(ctx, discrepancies); err != nil {
			return err
		}
		if err := s.autoResolve(ctx, run, discrepancies, internal, external, now); err != nil {
			return err
		}
		run.Checked = len(internal)
		run.Matched = domain.MatchedCount(internal, discrepancies)
		run.DiscrepancyCount = len(discrepancies)
		run.Status = domain.RunCompleted
		run.Error = ""
		run.FinishedAt = &now
		return s.runs.UpdateRun(ctx, run)
	})
	if err != nil {
		s.failRun(ctx, run, fmt.Sprintf("reconcile run: %v", err))
		return fmt.Errorf("reconcile run: %w", err)
	}
	return nil
}

func (s *ReconciliationService) autoResolve(
	ctx context.Context,
	run domain.Run,
	discrepancies []domain.Discrepancy,
	internal []domain.InternalOperation,
	external []domain.ExternalOperation,
	now time.Time,
) error {
	for _, discrepancy := range discrepancies {
		in, ok := findInternalOperation(internal, discrepancy.InternalRef)
		if !ok || !isUncertainOperation(in) {
			continue
		}
		ext, hasExternal := findExternalOperation(external, discrepancy.ExternalRef)
		cmd, ok := evidenceCommand(run, discrepancy, in, ext, hasExternal)
		if !ok {
			continue
		}
		if err := s.resolver.ResolveFromEvidence(ctx, cmd); err != nil {
			return fmt.Errorf("resolve discrepancy %s from evidence: %w", discrepancy.ID, err)
		}
		open, err := s.discrepancies.GetOpenDiscrepancy(ctx, run.TenantID, discrepancy.ProviderID, discrepancy.ExternalRef, string(discrepancy.Type))
		if err != nil {
			if errors.Is(err, ErrDiscrepancyNotFound) {
				continue
			}
			return err
		}
		resolvedAt := now
		open.Status = domain.DiscrepancyResolvedAuto
		open.Resolution = "automatic: " + cmd.Outcome
		open.ResolvedBy = "reconciliation"
		open.Reason = "external/internal evidence " + open.ExternalRef + " / " + open.InternalRef
		open.ResolvedAt = &resolvedAt
		if err := s.discrepancies.UpdateDiscrepancy(ctx, open); err != nil {
			return err
		}
	}
	return nil
}

func findInternalOperation(internal []domain.InternalOperation, ref string) (domain.InternalOperation, bool) {
	if ref == "" {
		return domain.InternalOperation{}, false
	}
	for _, op := range internal {
		if op.ProviderReference == ref || op.IdempotencyKey == ref {
			return op, true
		}
	}
	return domain.InternalOperation{}, false
}

func findExternalOperation(external []domain.ExternalOperation, ref string) (domain.ExternalOperation, bool) {
	if ref == "" {
		return domain.ExternalOperation{}, false
	}
	for _, op := range external {
		if op.ProviderReference == ref || op.IdempotencyKey == ref {
			return op, true
		}
	}
	return domain.ExternalOperation{}, false
}

func isUncertainOperation(op domain.InternalOperation) bool {
	if op.Operation == "REFUND" {
		return op.Status == "UNKNOWN" || op.Status == "PROCESSING" || op.Status == "PENDING"
	}
	return op.Status == "UNKNOWN"
}

func evidenceCommand(
	run domain.Run,
	discrepancy domain.Discrepancy,
	in domain.InternalOperation,
	ext domain.ExternalOperation,
	hasExternal bool,
) (ResolvePaymentCommand, bool) {
	paymentID := discrepancy.PaymentID
	if paymentID == "" {
		paymentID = in.PaymentID
	}
	if paymentID == "" {
		return ResolvePaymentCommand{}, false
	}
	if in.Operation == "REFUND" {
		outcome := "REFUND_FAILED"
		if hasExternal {
			switch ext.Status {
			case "SUCCEEDED":
				outcome = "REFUND_SETTLED"
			case "FAILED":
				outcome = "REFUND_FAILED"
			default:
				return ResolvePaymentCommand{}, false
			}
		}
		refundID := in.IdempotencyKey
		if hasExternal && ext.IdempotencyKey != "" {
			refundID = ext.IdempotencyKey
		}
		reference := in.ProviderReference
		if hasExternal {
			reference = ext.ProviderReference
		}
		return ResolvePaymentCommand{
			TenantID:          run.TenantID,
			PaymentID:         paymentID,
			ProviderReference: reference,
			Operation:         "REFUND",
			Outcome:           outcome,
			RefundID:          refundID,
		}, true
	}
	outcome := "FAILED"
	if hasExternal {
		switch ext.Status {
		case "SUCCEEDED":
			switch in.Operation {
			case "AUTHORIZE":
				outcome = "AUTHORIZED"
			case "CAPTURE":
				outcome = "CAPTURED"
			default:
				return ResolvePaymentCommand{}, false
			}
		case "FAILED":
			outcome = "FAILED"
		default:
			return ResolvePaymentCommand{}, false
		}
	}
	reference := in.ProviderReference
	if hasExternal {
		reference = ext.ProviderReference
	}
	return ResolvePaymentCommand{
		TenantID:          run.TenantID,
		PaymentID:         paymentID,
		ProviderReference: reference,
		Operation:         in.Operation,
		Outcome:           outcome,
	}, true
}

// ResolveDiscrepancyCommand resolves a discrepancy manually with an audited
// reason.
type ResolveDiscrepancyCommand struct {
	TenantID      string
	DiscrepancyID string
	Actor         string
	Resolution    string
	Reason        string
}

// ResolveDiscrepancy marks an OPEN discrepancy as RESOLVED_MANUAL and records
// an audit entry in the same transaction.
func (s *ReconciliationService) ResolveDiscrepancy(ctx context.Context, cmd ResolveDiscrepancyCommand) (domain.Discrepancy, error) {
	if cmd.TenantID == "" || cmd.DiscrepancyID == "" {
		return domain.Discrepancy{}, fmt.Errorf("%w: tenant and discrepancy are required", domain.ErrInvalidArgument)
	}
	reason := strings.TrimSpace(cmd.Reason)
	if reason == "" {
		return domain.Discrepancy{}, fmt.Errorf("%w: reason is required", domain.ErrInvalidArgument)
	}
	resolution := strings.TrimSpace(cmd.Resolution)
	if resolution == "" {
		resolution = "MANUAL"
	}
	actor := strings.TrimSpace(cmd.Actor)
	if actor == "" {
		return domain.Discrepancy{}, fmt.Errorf("%w: actor is required", domain.ErrInvalidArgument)
	}
	now := s.clock.Now().UTC()
	var resolved domain.Discrepancy
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		discrepancy, err := s.discrepancies.GetDiscrepancyForUpdate(ctx, cmd.TenantID, cmd.DiscrepancyID)
		if err != nil {
			return err
		}
		if discrepancy.Status != domain.DiscrepancyOpen {
			return fmt.Errorf("%w: discrepancy is already %s", ErrDiscrepancyConflict, discrepancy.Status)
		}
		discrepancy.Status = domain.DiscrepancyResolvedManual
		discrepancy.Resolution = resolution
		discrepancy.ResolvedBy = actor
		discrepancy.Reason = reason
		discrepancy.ResolvedAt = &now
		if err := s.discrepancies.UpdateDiscrepancy(ctx, discrepancy); err != nil {
			return err
		}
		if err := s.audit.Record(ctx, cmd.TenantID, actor, "reconciliation.discrepancy.resolved", "reconciliation_discrepancy", discrepancy.ID, resolution, reason); err != nil {
			return err
		}
		resolved = discrepancy
		return nil
	})
	if err != nil {
		return domain.Discrepancy{}, err
	}
	return resolved, nil
}

func (s *ReconciliationService) failRun(ctx context.Context, run domain.Run, reason string) {
	now := s.clock.Now().UTC()
	run.Status = domain.RunFailed
	run.Error = reason
	run.FinishedAt = &now
	_ = s.uow.WithinTenantTx(ctx, run.TenantID, func(ctx context.Context) error {
		return s.runs.UpdateRun(ctx, run)
	})
}

func encodeCursor(c DiscrepancyCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(raw string) (DiscrepancyCursor, error) {
	cursor, err := decodeRawCursor(raw)
	if err != nil {
		return DiscrepancyCursor{}, err
	}
	return DiscrepancyCursor(cursor), nil
}

func encodeRunCursor(c RunCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeRunCursor(raw string) (RunCursor, error) {
	cursor, err := decodeRawCursor(raw)
	if err != nil {
		return RunCursor{}, err
	}
	return RunCursor(cursor), nil
}

type rawCursor struct {
	CreatedAt time.Time
	ID        string
}

func decodeRawCursor(raw string) (rawCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return rawCursor{}, ErrInvalidCursor
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return rawCursor{}, ErrInvalidCursor
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return rawCursor{}, ErrInvalidCursor
	}
	return rawCursor{CreatedAt: ts.UTC(), ID: parts[1]}, nil
}
