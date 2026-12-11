package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
)

// Job types persisted in jobs.type.
const (
	TypeAIAnalysis = "AI_ANALYSIS"
)

// Job lifecycle statuses persisted in jobs.status (000001_init.up.sql).
// StatusCompleted is an alias for StatusDone ('DONE') to match both schema-design.md and domain terminology.
const (
	StatusQueued     = "QUEUED"
	StatusProcessing = "PROCESSING"
	StatusDone       = "DONE"
	StatusCompleted  = "DONE"
	StatusFailed     = "FAILED"
)

var (
	// ErrNoJobAvailable indicates the queue currently has no ready jobs to claim.
	ErrNoJobAvailable = errors.New("no ready job available in queue")

	// ErrJobLeaseLost indicates the worker lost its lease (fencing check failed).
	ErrJobLeaseLost = errors.New("job lease lost or owned by another worker")

	// ErrJobNotFound indicates the target job ID does not exist.
	ErrJobNotFound = errors.New("job not found")
)

// Job represents a row in the PostgreSQL jobs table.
type Job struct {
	ID             string          `json:"id"`
	Type           string          `json:"type"`
	Payload        json.RawMessage `json:"payload"`
	DedupeKey      *string         `json:"dedupe_key,omitempty"`
	Status         string          `json:"status"`
	Attempts       int             `json:"attempts"`
	MaxAttempts    int             `json:"max_attempts"`
	RunAt          time.Time       `json:"run_at"`
	LockedBy       *string         `json:"locked_by,omitempty"`
	LockedAt       *time.Time      `json:"locked_at,omitempty"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	LastError      *string         `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// EnqueueInput describes a new job to enqueue idempotently.
type EnqueueInput struct {
	Type        string
	Payload     any
	DedupeKey   string
	MaxAttempts int
	RunAt       time.Time
}

// ReapedJob describes a stuck PROCESSING job recovered by ReapStuck.
type ReapedJob struct {
	Job       Job
	Exhausted bool
}

// Store defines the persistence contract for the PostgreSQL job queue.
type Store interface {
	Enqueue(ctx context.Context, in EnqueueInput) (created bool, job Job, err error)
	ClaimNext(ctx context.Context, jobType string, workerID string, lease time.Duration) (Job, error)
	Complete(ctx context.Context, jobID string, workerID string) error
	FailOrRetry(ctx context.Context, jobID string, workerID string, permanent bool, errMsg string, retryBase, retryMax time.Duration) (exhausted bool, updated Job, err error)
	ReapStuck(ctx context.Context, limit int, retryBase, retryMax time.Duration) ([]ReapedJob, error)
	GetByID(ctx context.Context, jobID string) (Job, error)
}

// Repository implements Store against PostgreSQL using FOR UPDATE SKIP LOCKED, lease fencing,
// exponential backoff retries, and stuck job recovery ([D-06]).
type Repository struct {
	db  *database.DB
	clk clock.Clock
}

// NewRepository constructs a PostgreSQL-backed Job Queue repository.
func NewRepository(db *database.DB, clk clock.Clock) *Repository {
	if clk == nil {
		clk = clock.RealClock{}
	}
	return &Repository{
		db:  db,
		clk: clk,
	}
}

// NewWorkerID generates a unique fencing identifier `<hostname>-<pid>-<random_hex>` for a worker instance.
func NewWorkerID() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "worker"
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), hex.EncodeToString(rnd[:]))
}

// ComputeBackoff calculates deterministic exponential backoff `min(base * 2^(attempt-1), max)`
// for 1-based attempt counts.
func ComputeBackoff(attempt int, base, max time.Duration) time.Duration {
	if base <= 0 {
		base = 10 * time.Second
	}
	if max <= 0 {
		max = 120 * time.Second
	}
	if attempt <= 1 {
		if base > max {
			return max
		}
		return base
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d >= max/2 {
			return max
		}
		d *= 2
	}
	if d > max {
		return max
	}
	return d
}

// SanitizeErrorMessage truncates and scrubs potentially sensitive tokens/URLs before writing to jobs.last_error or notifications.last_error.
func SanitizeErrorMessage(msg string) string {
	cleaned := strings.TrimSpace(msg)
	if cleaned == "" {
		return "unknown job error"
	}
	lower := strings.ToLower(cleaned)
	for _, secretMarker := range []string{"postgres://", "postgresql://", "secret", "password", "token", "api_key", "x-goog-api-key", "aiza", "key=", "api.telegram.org/bot"} {
		if strings.Contains(lower, secretMarker) {
			cleaned = "redacted internal error"
			break
		}
	}
	if cleaned != "redacted internal error" && containsTelegramBotTokenPath(cleaned) {
		cleaned = "redacted internal error"
	}
	if len(cleaned) > 400 {
		cleaned = cleaned[:400]
	}
	return cleaned
}

func containsTelegramBotTokenPath(s string) bool {
	lower := strings.ToLower(s)
	idx := 0
	for {
		pos := strings.Index(lower[idx:], "/bot")
		if pos < 0 {
			return false
		}
		start := idx + pos + len("/bot")
		digits := 0
		i := start
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			digits++
			i++
		}
		if digits >= 5 && i < len(s) && s[i] == ':' {
			return true
		}
		idx = start
	}
}

const selectJobColumns = `
	id, type, payload, dedupe_key, status, attempts, max_attempts,
	run_at, locked_by, locked_at, lease_expires_at, last_error,
	created_at, updated_at
`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanJob(row rowScanner) (Job, error) {
	var j Job
	err := row.Scan(
		&j.ID, &j.Type, &j.Payload, &j.DedupeKey, &j.Status, &j.Attempts, &j.MaxAttempts,
		&j.RunAt, &j.LockedBy, &j.LockedAt, &j.LeaseExpiresAt, &j.LastError,
		&j.CreatedAt, &j.UpdatedAt,
	)
	return j, err
}

// Enqueue inserts a new QUEUED job idempotently using ON CONFLICT (dedupe_key) DO NOTHING.
// If a job with the same dedupe_key already exists, created=false and the existing job row are returned.
func (r *Repository) Enqueue(ctx context.Context, in EnqueueInput) (bool, Job, error) {
	jobType := strings.TrimSpace(in.Type)
	if jobType == "" {
		jobType = TypeAIAnalysis
	}
	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	now := r.clk.Now()
	runAt := in.RunAt
	if runAt.IsZero() {
		runAt = now
	}

	var payloadBytes []byte
	switch p := in.Payload.(type) {
	case []byte:
		payloadBytes = p
	case json.RawMessage:
		payloadBytes = p
	default:
		b, err := json.Marshal(in.Payload)
		if err != nil {
			return false, Job{}, fmt.Errorf("marshal job payload: %w", err)
		}
		payloadBytes = b
	}

	var dedupeParam *string
	if trimmedKey := strings.TrimSpace(in.DedupeKey); trimmedKey != "" {
		dedupeParam = &trimmedKey
	}

	job, err := scanJob(r.db.Pool().QueryRow(ctx, `
		INSERT INTO jobs (type, payload, dedupe_key, status, attempts, max_attempts, run_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'QUEUED', 0, $4, $5, $6, $6)
		ON CONFLICT (dedupe_key) DO NOTHING
		RETURNING `+selectJobColumns,
		jobType, payloadBytes, dedupeParam, maxAttempts, runAt, now,
	))
	if err != nil {
		if database.IsNotFound(err) && dedupeParam != nil {
			existing, getErr := scanJob(r.db.Pool().QueryRow(ctx, `
				SELECT `+selectJobColumns+` FROM jobs WHERE dedupe_key = $1
			`, *dedupeParam))
			if getErr != nil {
				return false, Job{}, fmt.Errorf("fetch existing deduplicated job: %w", getErr)
			}
			return false, existing, nil
		}
		return false, Job{}, fmt.Errorf("enqueue job: %w", err)
	}
	return true, job, nil
}

// ClaimNext atomically claims the next ready QUEUED job using FOR UPDATE SKIP LOCKED,
// setting status='PROCESSING', locked_by=workerID, locked_at=now, lease_expires_at=now+lease,
// and incrementing attempts by 1 (schema-design.md §3 query 1).
func (r *Repository) ClaimNext(ctx context.Context, jobType string, workerID string, lease time.Duration) (Job, error) {
	if strings.TrimSpace(workerID) == "" {
		return Job{}, errors.New("workerID is required to claim a job")
	}
	if lease <= 0 {
		lease = 90 * time.Second
	}
	now := r.clk.Now()
	leaseExpiresAt := now.Add(lease)

	var typeParam any
	if strings.TrimSpace(jobType) != "" {
		typeParam = strings.TrimSpace(jobType)
	}

	job, err := scanJob(r.db.Pool().QueryRow(ctx, `
		UPDATE jobs
		   SET status = 'PROCESSING',
		       locked_by = $1,
		       locked_at = $2,
		       lease_expires_at = $3,
		       attempts = attempts + 1,
		       updated_at = $2
		 WHERE id = (
		     SELECT id
		       FROM jobs
		      WHERE status = 'QUEUED'
		        AND run_at <= $2
		        AND ($4::text IS NULL OR type = $4)
		      ORDER BY run_at ASC, created_at ASC
		      FOR UPDATE SKIP LOCKED
		      LIMIT 1
		 )
		RETURNING `+selectJobColumns,
		strings.TrimSpace(workerID), now, leaseExpiresAt, typeParam,
	))
	if err != nil {
		if database.IsNotFound(err) {
			return Job{}, ErrNoJobAvailable
		}
		return Job{}, fmt.Errorf("claim next job: %w", err)
	}
	return job, nil
}

// Complete marks a PROCESSING job as DONE ('DONE') with a strict fencing check on locked_by = workerID.
func (r *Repository) Complete(ctx context.Context, jobID string, workerID string) error {
	now := r.clk.Now()
	tag, err := r.db.Pool().Exec(ctx, `
		UPDATE jobs
		   SET status = 'DONE',
		       locked_by = NULL,
		       locked_at = NULL,
		       lease_expires_at = NULL,
		       updated_at = $3
		 WHERE id = $1
		   AND status = 'PROCESSING'
		   AND locked_by = $2
	`, strings.TrimSpace(jobID), strings.TrimSpace(workerID), now)
	if err != nil {
		return fmt.Errorf("complete job %s: %w", jobID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrJobLeaseLost
	}
	return nil
}

// FailOrRetry transitions a PROCESSING job owned by workerID either back to QUEUED with exponential backoff
// (when !permanent and attempts < max_attempts) or permanently to FAILED (when permanent or attempts >= max_attempts).
func (r *Repository) FailOrRetry(
	ctx context.Context,
	jobID string,
	workerID string,
	permanent bool,
	errMsg string,
	retryBase, retryMax time.Duration,
) (bool, Job, error) {
	now := r.clk.Now()
	safeErr := SanitizeErrorMessage(errMsg)

	// Read current attempts and max_attempts under fencing check
	var attempts, maxAttempts int
	err := r.db.Pool().QueryRow(ctx, `
		SELECT attempts, max_attempts
		  FROM jobs
		 WHERE id = $1
		   AND status = 'PROCESSING'
		   AND locked_by = $2
		   FOR UPDATE
	`, strings.TrimSpace(jobID), strings.TrimSpace(workerID)).Scan(&attempts, &maxAttempts)
	if err != nil {
		if database.IsNotFound(err) {
			return false, Job{}, ErrJobLeaseLost
		}
		return false, Job{}, fmt.Errorf("inspect job for fail/retry: %w", err)
	}

	exhausted := permanent || attempts >= maxAttempts
	if exhausted {
		updated, err := scanJob(r.db.Pool().QueryRow(ctx, `
			UPDATE jobs
			   SET status = 'FAILED',
			       locked_by = NULL,
			       locked_at = NULL,
			       lease_expires_at = NULL,
			       last_error = $3,
			       updated_at = $4
			 WHERE id = $1
			   AND status = 'PROCESSING'
			   AND locked_by = $2
			RETURNING `+selectJobColumns,
			strings.TrimSpace(jobID), strings.TrimSpace(workerID), safeErr, now,
		))
		if err != nil {
			if database.IsNotFound(err) {
				return false, Job{}, ErrJobLeaseLost
			}
			return false, Job{}, fmt.Errorf("mark job failed: %w", err)
		}
		return true, updated, nil
	}

	backoff := ComputeBackoff(attempts, retryBase, retryMax)
	nextRunAt := now.Add(backoff)
	updated, err := scanJob(r.db.Pool().QueryRow(ctx, `
		UPDATE jobs
		   SET status = 'QUEUED',
		       locked_by = NULL,
		       locked_at = NULL,
		       lease_expires_at = NULL,
		       run_at = $3,
		       last_error = $4,
		       updated_at = $5
		 WHERE id = $1
		   AND status = 'PROCESSING'
		   AND locked_by = $2
		RETURNING `+selectJobColumns,
		strings.TrimSpace(jobID), strings.TrimSpace(workerID), nextRunAt, safeErr, now,
	))
	if err != nil {
		if database.IsNotFound(err) {
			return false, Job{}, ErrJobLeaseLost
		}
		return false, Job{}, fmt.Errorf("re-queue job for retry: %w", err)
	}
	return false, updated, nil
}

// ReapStuck finds up to limit stuck jobs in PROCESSING status whose lease_expires_at < now
// using FOR UPDATE SKIP LOCKED and atomically either re-queues them (if attempts < max_attempts)
// or transitions them to FAILED (if attempts >= max_attempts) (schema-design.md §3 query 2 & backend-design.md §5.2).
func (r *Repository) ReapStuck(ctx context.Context, limit int, retryBase, retryMax time.Duration) ([]ReapedJob, error) {
	if limit <= 0 {
		limit = 10
	}
	now := r.clk.Now()

	tx, err := r.db.Pool().Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin reap stuck jobs tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT `+selectJobColumns+`
		  FROM jobs
		 WHERE status = 'PROCESSING'
		   AND lease_expires_at < $1
		 ORDER BY lease_expires_at ASC
		 FOR UPDATE SKIP LOCKED
		 LIMIT $2
	`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("select stuck jobs: %w", err)
	}

	var stuck []Job
	for rows.Next() {
		j, scanErr := scanJob(rows)
		if scanErr != nil {
			rows.Close()
			return nil, fmt.Errorf("scan stuck job: %w", scanErr)
		}
		stuck = append(stuck, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate stuck jobs: %w", err)
	}
	rows.Close()

	reaped := make([]ReapedJob, 0, len(stuck))
	for _, j := range stuck {
		exhausted := j.Attempts >= j.MaxAttempts
		leaseErr := "lease expired (worker crash or timeout)"
		var updated Job
		var upErr error
		if exhausted {
			updated, upErr = scanJob(tx.QueryRow(ctx, `
				UPDATE jobs
				   SET status = 'FAILED',
				       locked_by = NULL,
				       locked_at = NULL,
				       lease_expires_at = NULL,
				       last_error = $2,
				       updated_at = $3
				 WHERE id = $1
				RETURNING `+selectJobColumns,
				j.ID, leaseErr, now,
			))
		} else {
			backoff := ComputeBackoff(j.Attempts, retryBase, retryMax)
			nextRunAt := now.Add(backoff)
			updated, upErr = scanJob(tx.QueryRow(ctx, `
				UPDATE jobs
				   SET status = 'QUEUED',
				       locked_by = NULL,
				       locked_at = NULL,
				       lease_expires_at = NULL,
				       run_at = $2,
				       last_error = $3,
				       updated_at = $4
				 WHERE id = $1
				RETURNING `+selectJobColumns,
				j.ID, nextRunAt, leaseErr, now,
			))
		}
		if upErr != nil {
			return nil, fmt.Errorf("recover stuck job %s: %w", j.ID, upErr)
		}
		reaped = append(reaped, ReapedJob{
			Job:       updated,
			Exhausted: exhausted,
		})
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit reap stuck jobs tx: %w", err)
	}
	return reaped, nil
}

// GetByID retrieves a job row by UUID.
func (r *Repository) GetByID(ctx context.Context, jobID string) (Job, error) {
	j, err := scanJob(r.db.Pool().QueryRow(ctx, `
		SELECT `+selectJobColumns+` FROM jobs WHERE id = $1
	`, strings.TrimSpace(jobID)))
	if err != nil {
		if database.IsNotFound(err) {
			return Job{}, ErrJobNotFound
		}
		return Job{}, fmt.Errorf("get job by id: %w", err)
	}
	return j, nil
}
