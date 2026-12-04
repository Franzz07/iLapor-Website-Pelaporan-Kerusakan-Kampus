package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/jobs"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/storage"
)

// ReportWorkflow defines the Report service & persistence operations required by the AI worker runner.
// By calling ApplyAIClassification and MarkNeedsReview on report.Service, the worker never duplicates
// report status transition or manual-classification-protection logic.
type ReportWorkflow interface {
	ApplyAIClassification(ctx context.Context, in report.AIClassificationInput) (applied bool, rep report.Report, err error)
	MarkNeedsReview(ctx context.Context, reportID string, note string) (applied bool, rep report.Report, err error)
}

// ReportLoader loads the privacy-safe report fields and BEFORE attachment keys needed for AI analysis,
// and records audit rows in ai_analyses.
type ReportLoader interface {
	LoadReportForAnalysis(ctx context.Context, reportID string) (ReportSnapshot, error)
	MarkReportAIProcessing(ctx context.Context, reportID string) error
	SaveAnalysisAttempt(ctx context.Context, rec AttemptRecord) error
}

// ReportSnapshot contains only the report fields needed by the AI runner (no reporter PII).
type ReportSnapshot struct {
	ID             string
	Description    string
	LocationNote   string
	Status         string
	AIStatus       string
	CategorySource *string
	PrioritySource *string
	BeforePhotos   []BeforePhotoRef
}

// BeforePhotoRef describes a stored BEFORE photo on the shared volume.
type BeforePhotoRef struct {
	StorageKey string
	MimeType   string
}

// AttemptRecord represents an audit row to persist in ai_analyses (000001_init.up.sql).
type AttemptRecord struct {
	ReportID         string
	Attempt          int
	Provider         string
	Model            string
	PromptVersion    string
	Status           string // PROCESSING | COMPLETED | FAILED
	DamageSummary    *string
	PriorityScore    *int
	LocationCategory *string
	PriorityReason   *string
	RawResponse      json.RawMessage
	ErrorCode        *string
	ErrorMessage     *string
	StartedAt        time.Time
	FinishedAt       *time.Time
}

// Repository implements ReportLoader against PostgreSQL.
type Repository struct {
	db *database.DB
}

// NewRepository constructs a PostgreSQL-backed analysis repository.
func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

// LoadReportForAnalysis loads the report's status, description, location note, and BEFORE attachment references.
// Reporter personal data (full_name, email) is never queried or loaded (system-design.md §8).
func (r *Repository) LoadReportForAnalysis(ctx context.Context, reportID string) (ReportSnapshot, error) {
	var snap ReportSnapshot
	var locNote *string
	err := r.db.Pool().QueryRow(ctx, `
		SELECT id, description, location_note, status, ai_status, category_source, priority_source
		  FROM reports
		 WHERE id = $1
	`, strings.TrimSpace(reportID)).Scan(
		&snap.ID, &snap.Description, &locNote, &snap.Status, &snap.AIStatus,
		&snap.CategorySource, &snap.PrioritySource,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return ReportSnapshot{}, report.ErrReportNotFound
		}
		return ReportSnapshot{}, fmt.Errorf("load report for analysis: %w", err)
	}
	if locNote != nil {
		snap.LocationNote = *locNote
	}

	rows, err := r.db.Pool().Query(ctx, `
		SELECT storage_key, mime_type
		  FROM report_attachments
		 WHERE report_id = $1
		   AND kind = $2
		   AND mime_type LIKE 'image/%'
		 ORDER BY created_at ASC, id ASC
	`, snap.ID, attachment.KindBefore)
	if err != nil {
		return ReportSnapshot{}, fmt.Errorf("query before attachments for analysis: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var p BeforePhotoRef
		if err := rows.Scan(&p.StorageKey, &p.MimeType); err != nil {
			return ReportSnapshot{}, fmt.Errorf("scan before attachment ref: %w", err)
		}
		snap.BeforePhotos = append(snap.BeforePhotos, p)
	}
	return snap, rows.Err()
}

// MarkReportAIProcessing sets reports.ai_status = 'PROCESSING' ONLY if the report is still SUBMITTED
// and has not been manually classified by an admin.
func (r *Repository) MarkReportAIProcessing(ctx context.Context, reportID string) error {
	_, err := r.db.Pool().Exec(ctx, `
		UPDATE reports
		   SET ai_status = 'PROCESSING',
		       updated_at = now()
		 WHERE id = $1
		   AND status = 'SUBMITTED'
		   AND category_source IS NULL
		   AND priority_source IS NULL
	`, strings.TrimSpace(reportID))
	return err
}

// SaveAnalysisAttempt inserts or updates the ai_analyses row for (report_id, attempt).
func (r *Repository) SaveAnalysisAttempt(ctx context.Context, rec AttemptRecord) error {
	provider := strings.TrimSpace(rec.Provider)
	if provider == "" {
		provider = ProviderMock
	}
	promptVer := strings.TrimSpace(rec.PromptVersion)
	if promptVer == "" {
		promptVer = DefaultPromptVersion
	}
	var modelPtr *string
	if strings.TrimSpace(rec.Model) != "" {
		m := strings.TrimSpace(rec.Model)
		modelPtr = &m
	}
	var rawParam any
	if len(rec.RawResponse) > 0 {
		rawParam = rec.RawResponse
	}

	_, err := r.db.Pool().Exec(ctx, `
		INSERT INTO ai_analyses (
			report_id, attempt, provider, model, prompt_version, status,
			damage_summary, priority_score, location_category, priority_reason,
			raw_response, error_code, error_message, started_at, finished_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (report_id, attempt) DO UPDATE
		   SET status = EXCLUDED.status,
		       damage_summary = EXCLUDED.damage_summary,
		       priority_score = EXCLUDED.priority_score,
		       location_category = EXCLUDED.location_category,
		       priority_reason = EXCLUDED.priority_reason,
		       raw_response = EXCLUDED.raw_response,
		       error_code = EXCLUDED.error_code,
		       error_message = EXCLUDED.error_message,
		       finished_at = EXCLUDED.finished_at
	`,
		rec.ReportID, rec.Attempt, provider, modelPtr, promptVer, rec.Status,
		rec.DamageSummary, rec.PriorityScore, rec.LocationCategory, rec.PriorityReason,
		rawParam, rec.ErrorCode, rec.ErrorMessage, rec.StartedAt, rec.FinishedAt,
	)
	if err != nil {
		return fmt.Errorf("save ai_analyses attempt: %w", err)
	}
	return nil
}

// RunnerConfig holds timing and concurrency parameters for the AI worker runner.
type RunnerConfig struct {
	WorkerID       string
	Concurrency    int
	PollInterval   time.Duration
	ReaperInterval time.Duration
	JobLease       time.Duration
	AnalyzeTimeout time.Duration
	RetryBase      time.Duration
	RetryMax       time.Duration
	MaxPhotoBytes  int64
}

// Runner coordinates claiming AI_ANALYSIS jobs from PostgreSQL, invoking the Analyzer,
// recording ai_analyses attempts, and delegating report transitions to ReportWorkflow
// (ApplyAIClassification / MarkNeedsReview) with panic recovery and lease fencing ([D-06]).
type Runner struct {
	queue    jobs.Store
	loader   ReportLoader
	workflow ReportWorkflow
	analyzer Analyzer
	fileStor storage.Storage
	clk      clock.Clock
	logger   *slog.Logger
	cfg      RunnerConfig
}

// NewRunner constructs an AI job runner and reaper.
func NewRunner(
	queue jobs.Store,
	loader ReportLoader,
	workflow ReportWorkflow,
	analyzer Analyzer,
	fileStor storage.Storage,
	clk clock.Clock,
	logger *slog.Logger,
	cfg RunnerConfig,
) *Runner {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if strings.TrimSpace(cfg.WorkerID) == "" {
		cfg.WorkerID = jobs.NewWorkerID()
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 2 * time.Second
	}
	if cfg.ReaperInterval <= 0 {
		cfg.ReaperInterval = 30 * time.Second
	}
	if cfg.JobLease <= 0 {
		cfg.JobLease = 90 * time.Second
	}
	if cfg.AnalyzeTimeout <= 0 {
		cfg.AnalyzeTimeout = 30 * time.Second
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = 10 * time.Second
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 120 * time.Second
	}
	if cfg.MaxPhotoBytes <= 0 {
		cfg.MaxPhotoBytes = 5 * 1024 * 1024
	}
	return &Runner{
		queue:    queue,
		loader:   loader,
		workflow: workflow,
		analyzer: analyzer,
		fileStor: fileStor,
		clk:      clk,
		logger:   logger,
		cfg:      cfg,
	}
}

// WorkerID returns this runner's unique fencing identity.
func (r *Runner) WorkerID() string {
	return r.cfg.WorkerID
}

type aiJobPayload struct {
	ReportID string `json:"report_id"`
}

// ProcessNext claims and processes at most one ready AI_ANALYSIS job.
// It returns processed=false, err=nil when no job is currently ready in the queue.
// Panic inside the analyzer or processing path is recovered safely and transitions the job via FailOrRetry
// so a single bad payload or panic never crashes the worker process.
func (r *Runner) ProcessNext(ctx context.Context) (processed bool, err error) {
	job, claimErr := r.queue.ClaimNext(ctx, jobs.TypeAIAnalysis, r.cfg.WorkerID, r.cfg.JobLease)
	if claimErr != nil {
		if errors.Is(claimErr, jobs.ErrNoJobAvailable) {
			return false, nil
		}
		return false, claimErr
	}

	var payload aiJobPayload
	if unmarshalErr := json.Unmarshal(job.Payload, &payload); unmarshalErr != nil || !report.IsValidUUID(payload.ReportID) {
		r.logger.WarnContext(ctx, "invalid AI_ANALYSIS job payload; marking permanent failure",
			slog.String("job_id", job.ID),
			slog.String("worker_id", r.cfg.WorkerID),
		)
		_, _, _ = r.queue.FailOrRetry(ctx, job.ID, r.cfg.WorkerID, true, "invalid job payload report_id", r.cfg.RetryBase, r.cfg.RetryMax)
		return true, nil
	}

	reportID := strings.TrimSpace(payload.ReportID)
	defer func() {
		if rec := recover(); rec != nil {
			panicMsg := fmt.Sprintf("analyzer panic recovered: %v", rec)
			r.logger.ErrorContext(ctx, "recovered panic during AI job execution",
				slog.String("job_id", job.ID),
				slog.String("report_id", reportID),
				slog.String("worker_id", r.cfg.WorkerID),
				slog.Any("panic", rec),
			)
			r.handleFailure(context.Background(), job, reportID, r.clk.Now(), "PANIC", panicMsg)
			processed = true
			err = nil
		}
	}()

	r.executeClaimedJob(ctx, job, reportID)
	return true, nil
}

func (r *Runner) executeClaimedJob(ctx context.Context, job jobs.Job, reportID string) {
	startedAt := r.clk.Now()
	r.logger.InfoContext(ctx, "claimed AI_ANALYSIS job",
		slog.String("job_id", job.ID),
		slog.String("report_id", reportID),
		slog.Int("attempt", job.Attempts),
		slog.Int("max_attempts", job.MaxAttempts),
		slog.String("worker_id", r.cfg.WorkerID),
	)

	// 1. Load report and verify relevance before calling Analyzer (system-workflow.md §2.2 step 1).
	snap, err := r.loader.LoadReportForAnalysis(ctx, reportID)
	if err != nil {
		if errors.Is(err, report.ErrReportNotFound) {
			// Report was deleted; complete job cleanly so it does not loop forever
			_ = r.queue.Complete(ctx, job.ID, r.cfg.WorkerID)
			return
		}
		r.handleFailure(ctx, job, reportID, startedAt, ErrCodeNetwork, err.Error())
		return
	}

	// If report is already manually classified by Admin or no longer in SUBMITTED/NEEDS_REVIEW,
	// mark the job DONE safely without invoking AI or overwriting reports (backend-design.md §5.2).
	isManualClassified := snap.CategorySource != nil || snap.PrioritySource != nil
	if isManualClassified || (snap.Status != report.StatusSubmitted && snap.Status != report.StatusNeedsReview) {
		r.logger.InfoContext(ctx, "skipping stale AI_ANALYSIS job (report already classified or transitioned)",
			slog.String("job_id", job.ID),
			slog.String("report_id", reportID),
			slog.String("report_status", snap.Status),
		)
		_ = r.queue.Complete(ctx, job.ID, r.cfg.WorkerID)
		return
	}

	if snap.Status == report.StatusSubmitted {
		_ = r.loader.MarkReportAIProcessing(ctx, reportID)
	}

	// Record PROCESSING attempt in ai_analyses
	_ = r.loader.SaveAnalysisAttempt(ctx, AttemptRecord{
		ReportID:      reportID,
		Attempt:       job.Attempts,
		Provider:      ProviderMock,
		PromptVersion: DefaultPromptVersion,
		Status:        "PROCESSING",
		StartedAt:     startedAt,
	})

	// 2. Load BEFORE photos from shared volume /data/uploads (if any); skip video attachments
	// because AI analysis currently uses only the description and photo evidence.
	photos := make([]PhotoInput, 0, len(snap.BeforePhotos))
	if r.fileStor != nil {
		for _, pref := range snap.BeforePhotos {
			if !attachment.IsImageMime(pref.MimeType) {
				continue
			}
			rc, openErr := r.fileStor.Open(ctx, pref.StorageKey)
			if openErr != nil {
				r.handleFailure(ctx, job, reportID, startedAt, ErrCodeNetwork, "read before photo from shared storage failed")
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(rc, r.cfg.MaxPhotoBytes+1))
			_ = rc.Close()
			if readErr != nil {
				r.handleFailure(ctx, job, reportID, startedAt, ErrCodeNetwork, "read before photo stream failed")
				return
			}
			photos = append(photos, PhotoInput{
				MimeType: pref.MimeType,
				Data:     data,
			})
		}
	}

	// 3. Execute Analyzer under AnalyzeTimeout without sending any reporter PII
	analyzeCtx, cancel := context.WithTimeout(ctx, r.cfg.AnalyzeTimeout)
	rawRes, analyzeErr := r.analyzer.Analyze(analyzeCtx, Input{
		ReportID:     reportID,
		Description:  snap.Description,
		LocationNote: snap.LocationNote,
		Photos:       photos,
	})
	cancel()

	if analyzeErr != nil {
		errCode := ErrCodeNetwork
		if errors.Is(analyzeErr, context.DeadlineExceeded) {
			errCode = ErrCodeTimeout
		}
		r.handleFailure(ctx, job, reportID, startedAt, errCode, analyzeErr.Error())
		return
	}

	// 4. Strictly validate Analyzer output (enum category, priority 1..5, summary & reason non-empty)
	validRes, valErr := ValidateResult(rawRes)
	if valErr != nil {
		r.handleFailure(ctx, job, reportID, startedAt, ErrCodeInvalidOutput, valErr.Error())
		return
	}

	// 5. Verify our job lease is still valid before applying classification (fencing check)
	currentJob, getErr := r.queue.GetByID(ctx, job.ID)
	if getErr != nil || currentJob.Status != jobs.StatusProcessing || currentJob.LockedBy == nil || *currentJob.LockedBy != r.cfg.WorkerID {
		r.logger.WarnContext(ctx, "AI job lease lost before commit; discarding result to prevent split-brain overwrite",
			slog.String("job_id", job.ID),
			slog.String("report_id", reportID),
			slog.String("worker_id", r.cfg.WorkerID),
		)
		return
	}

	finishedAt := r.clk.Now()
	_ = r.loader.SaveAnalysisAttempt(ctx, AttemptRecord{
		ReportID:         reportID,
		Attempt:          job.Attempts,
		Provider:         validRes.Provider,
		Model:            validRes.Model,
		PromptVersion:    validRes.PromptVersion,
		Status:           "COMPLETED",
		DamageSummary:    &validRes.DamageSummary,
		PriorityScore:    &validRes.PriorityScore,
		LocationCategory: &validRes.LocationCategory,
		PriorityReason:   &validRes.PriorityReason,
		RawResponse:      validRes.RawResponse,
		StartedAt:        startedAt,
		FinishedAt:       &finishedAt,
	})

	// 6. For NEEDS_REVIEW retry ([D-24]), keep report in NEEDS_REVIEW (result stored in ai_analyses as suggestion only).
	// For SUBMITTED reports, delegate to report.Service.ApplyAIClassification which enforces the anti-overwrite guard.
	if snap.Status == report.StatusSubmitted {
		applied, _, applyErr := r.workflow.ApplyAIClassification(ctx, report.AIClassificationInput{
			ReportID:         reportID,
			LocationCategory: validRes.LocationCategory,
			PriorityScore:    validRes.PriorityScore,
			DamageSummary:    validRes.DamageSummary,
			PriorityReason:   validRes.PriorityReason,
		})
		if applyErr != nil {
			r.handleFailure(ctx, job, reportID, startedAt, ErrCodeNetwork, applyErr.Error())
			return
		}
		r.logger.InfoContext(ctx, "AI classification processed",
			slog.String("job_id", job.ID),
			slog.String("report_id", reportID),
			slog.Bool("applied_to_report", applied),
			slog.String("category", validRes.LocationCategory),
			slog.Int("priority_score", validRes.PriorityScore),
		)
	}

	// 7. Complete job with fencing check
	if compErr := r.queue.Complete(ctx, job.ID, r.cfg.WorkerID); compErr != nil {
		r.logger.WarnContext(ctx, "failed to mark AI job complete",
			slog.String("job_id", job.ID),
			slog.String("report_id", reportID),
			slog.String("error", compErr.Error()),
		)
	}
}

func (r *Runner) handleFailure(ctx context.Context, job jobs.Job, reportID string, startedAt time.Time, errCode, rawErrMsg string) {
	finishedAt := r.clk.Now()
	safeMsg := jobs.SanitizeErrorMessage(rawErrMsg)

	_ = r.loader.SaveAnalysisAttempt(ctx, AttemptRecord{
		ReportID:      reportID,
		Attempt:       job.Attempts,
		Provider:      ProviderMock,
		PromptVersion: DefaultPromptVersion,
		Status:        "FAILED",
		ErrorCode:     &errCode,
		ErrorMessage:  &safeMsg,
		StartedAt:     startedAt,
		FinishedAt:    &finishedAt,
	})

	exhausted, _, failErr := r.queue.FailOrRetry(ctx, job.ID, r.cfg.WorkerID, false, safeMsg, r.cfg.RetryBase, r.cfg.RetryMax)
	if failErr != nil {
		r.logger.WarnContext(ctx, "failed to record job failure/retry (lease may have expired)",
			slog.String("job_id", job.ID),
			slog.String("report_id", reportID),
			slog.String("error", failErr.Error()),
		)
		return
	}

	if exhausted {
		note := fmt.Sprintf("Analisis AI gagal setelah %d percobaan (%s); menunggu klasifikasi manual admin.", job.Attempts, errCode)
		applied, _, revErr := r.workflow.MarkNeedsReview(ctx, reportID, note)
		if revErr != nil {
			r.logger.ErrorContext(ctx, "failed to transition report to NEEDS_REVIEW after AI retries exhausted",
				slog.String("job_id", job.ID),
				slog.String("report_id", reportID),
				slog.String("error", revErr.Error()),
			)
			return
		}
		r.logger.WarnContext(ctx, "AI job exhausted max attempts; report transitioned to NEEDS_REVIEW",
			slog.String("job_id", job.ID),
			slog.String("report_id", reportID),
			slog.Int("attempts", job.Attempts),
			slog.Bool("needs_review_applied", applied),
		)
		return
	}

	r.logger.InfoContext(ctx, "AI job scheduled for retry with exponential backoff",
		slog.String("job_id", job.ID),
		slog.String("report_id", reportID),
		slog.Int("attempt", job.Attempts),
		slog.String("error_code", errCode),
	)
}

// ReapOnce recovers stuck PROCESSING jobs whose leases have expired (e.g., due to worker crash/OOM),
// marking any stuck PROCESSING ai_analyses attempts as FAILED (WORKER_TIMEOUT) and transitioning
// exhausted reports to NEEDS_REVIEW via ReportWorkflow.MarkNeedsReview ([D-06]).
func (r *Runner) ReapOnce(ctx context.Context) (int, error) {
	reaped, err := r.queue.ReapStuck(ctx, 10, r.cfg.RetryBase, r.cfg.RetryMax)
	if err != nil {
		return 0, err
	}

	now := r.clk.Now()
	for _, item := range reaped {
		var payload aiJobPayload
		_ = json.Unmarshal(item.Job.Payload, &payload)
		reportID := strings.TrimSpace(payload.ReportID)

		if report.IsValidUUID(reportID) {
			errCode := ErrCodeWorkerTimeout
			errMsg := "worker lease expired while job was in PROCESSING"
			_ = r.loader.SaveAnalysisAttempt(ctx, AttemptRecord{
				ReportID:      reportID,
				Attempt:       item.Job.Attempts,
				Provider:      ProviderMock,
				PromptVersion: DefaultPromptVersion,
				Status:        "FAILED",
				ErrorCode:     &errCode,
				ErrorMessage:  &errMsg,
				StartedAt:     now,
				FinishedAt:    &now,
			})

			if item.Exhausted {
				note := fmt.Sprintf("Analisis AI melampaui batas waktu worker setelah %d percobaan; menunggu klasifikasi manual admin.", item.Job.Attempts)
				_, _, _ = r.workflow.MarkNeedsReview(ctx, reportID, note)
			}
		}

		r.logger.WarnContext(ctx, "reaped stuck PROCESSING job",
			slog.String("job_id", item.Job.ID),
			slog.String("report_id", reportID),
			slog.Int("attempts", item.Job.Attempts),
			slog.Bool("exhausted", item.Exhausted),
		)
	}
	return len(reaped), nil
}

// RunAIRunnerLoop runs N concurrent AI job worker loops until ctx is cancelled.
func (r *Runner) RunAIRunnerLoop(ctx context.Context) {
	concurrency := r.cfg.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					r.logger.ErrorContext(ctx, "AI runner loop goroutine panic recovered",
						slog.Int("slot", slot),
						slog.Any("panic", rec),
					)
				}
			}()

			ticker := time.NewTicker(r.cfg.PollInterval)
			defer ticker.Stop()

			for {
				// Drain all immediately available jobs before waiting for the next tick
				for {
					if ctx.Err() != nil {
						return
					}
					processed, err := r.ProcessNext(ctx)
					if err != nil {
						r.logger.ErrorContext(ctx, "AI runner poll error",
							slog.Int("slot", slot),
							slog.String("error", err.Error()),
						)
						break
					}
					if !processed {
						break
					}
				}

				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}(i)
	}
	wg.Wait()
}

// RunReaperLoop periodically runs ReapOnce to recover stuck PROCESSING jobs until ctx is cancelled.
func (r *Runner) RunReaperLoop(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			r.logger.ErrorContext(ctx, "job reaper loop panic recovered", slog.Any("panic", rec))
		}
	}()

	ticker := time.NewTicker(r.cfg.ReaperInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.ReapOnce(ctx); err != nil && ctx.Err() == nil {
				r.logger.ErrorContext(ctx, "job reaper iteration error", slog.String("error", err.Error()))
			}
		}
	}
}
