package analysis

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/jobs"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/storage"
	"ilapor/backend/migrations"
)

type adjustableClock struct {
	mu  sync.Mutex
	now time.Time
}

func newAdjustableClock(t time.Time) *adjustableClock {
	return &adjustableClock{now: t.UTC()}
}

func (c *adjustableClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *adjustableClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type funcAnalyzer struct {
	fn func(ctx context.Context, in Input) (Result, error)
}

func (f funcAnalyzer) Analyze(ctx context.Context, in Input) (Result, error) {
	return f.fn(ctx, in)
}

func TestMockAnalyzerAndValidateResult(t *testing.T) {
	ctx := context.Background()
	mock := NewMockAnalyzer()

	tests := []struct {
		name         string
		in           Input
		wantCategory string
		wantPriority int
	}{
		{
			name: "classroom projector power failure -> CLASSROOM P4",
			in: Input{
				ReportID:     "10000000-0000-4000-8000-000000000001",
				Description:  "Proyektor ruang kuliah 3.04 mati total sejak pagi.",
				LocationNote: "Gedung TULT Ruang 3.04",
			},
			wantCategory: report.CategoryClassroom,
			wantPriority: 4,
		},
		{
			name: "public infrastructure elevator emergency -> PUBLIC_INFRASTRUCTURE P5",
			in: Input{
				ReportID:     "10000000-0000-4000-8000-000000000002",
				Description:  "Ada mahasiswa terjebak di lift gedung utama dan muncul asap.",
				LocationNote: "Lift Koridor Utama Gedung Rektorat",
			},
			wantCategory: report.CategoryPublicInfrastructure,
			wantPriority: 5,
		},
		{
			name: "public toilet clogged -> PUBLIC_INFRASTRUCTURE P3",
			in: Input{
				ReportID:     "10000000-0000-4000-8000-000000000003",
				Description:  "Washtafel dan saluran air toilet umum lantai 1 mampet.",
				LocationNote: "Toilet Umum Koridor Barat",
			},
			wantCategory: report.CategoryPublicInfrastructure,
			wantPriority: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := mock.Analyze(ctx, tt.in)
			if err != nil {
				t.Fatalf("MockAnalyzer.Analyze: %v", err)
			}
			valid, err := ValidateResult(res)
			if err != nil {
				t.Fatalf("ValidateResult: %v", err)
			}
			if valid.LocationCategory != tt.wantCategory || valid.PriorityScore != tt.wantPriority {
				t.Fatalf("got (%s, P%d), want (%s, P%d)", valid.LocationCategory, valid.PriorityScore, tt.wantCategory, tt.wantPriority)
			}
		})
	}

	// ValidateResult rejects invalid categories, out-of-range priority scores, and empty summaries
	t.Run("validate_result_rejects_invalid_outputs", func(t *testing.T) {
		invalidCases := []Result{
			{LocationCategory: "UNKNOWN", PriorityScore: 3, DamageSummary: "Valid summary", PriorityReason: "Valid reason"},
			{LocationCategory: report.CategoryClassroom, PriorityScore: 0, DamageSummary: "Valid summary", PriorityReason: "Valid reason"},
			{LocationCategory: report.CategoryClassroom, PriorityScore: 6, DamageSummary: "Valid summary", PriorityReason: "Valid reason"},
			{LocationCategory: report.CategoryClassroom, PriorityScore: 3, DamageSummary: "abc", PriorityReason: "Valid reason"},
			{LocationCategory: report.CategoryClassroom, PriorityScore: 3, DamageSummary: "Valid summary", PriorityReason: "abc"},
		}
		for i, c := range invalidCases {
			if _, err := ValidateResult(c); !errors.Is(err, ErrInvalidAIOutput) {
				t.Errorf("case %d: expected ErrInvalidAIOutput, got %v", i, err)
			}
		}
	})
}

// memoryQueue implements jobs.Store in memory for unit testing the AI runner.
type memoryQueue struct {
	mu   sync.Mutex
	clk  *adjustableClock
	jobs map[string]jobs.Job
	seq  int
}

func newMemoryQueue(clk *adjustableClock) *memoryQueue {
	return &memoryQueue{
		clk:  clk,
		jobs: make(map[string]jobs.Job),
	}
}

func (q *memoryQueue) Enqueue(_ context.Context, in jobs.EnqueueInput) (bool, jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if in.DedupeKey != "" {
		for _, j := range q.jobs {
			if j.DedupeKey != nil && *j.DedupeKey == in.DedupeKey {
				return false, j, nil
			}
		}
	}
	q.seq++
	b, _ := json.Marshal(in.Payload)
	maxAtt := in.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 3
	}
	now := q.clk.Now()
	var dk *string
	if in.DedupeKey != "" {
		k := in.DedupeKey
		dk = &k
	}
	j := jobs.Job{
		ID:          fmt.Sprintf("job-%d", q.seq),
		Type:        jobs.TypeAIAnalysis,
		Payload:     b,
		DedupeKey:   dk,
		Status:      jobs.StatusQueued,
		Attempts:    0,
		MaxAttempts: maxAtt,
		RunAt:       now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	q.jobs[j.ID] = j
	return true, j, nil
}

func (q *memoryQueue) ClaimNext(_ context.Context, _ string, workerID string, lease time.Duration) (jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clk.Now()
	for id, j := range q.jobs {
		if j.Status == jobs.StatusQueued && !j.RunAt.After(now) {
			j.Status = jobs.StatusProcessing
			j.Attempts++
			w := workerID
			j.LockedBy = &w
			j.LockedAt = &now
			exp := now.Add(lease)
			j.LeaseExpiresAt = &exp
			j.UpdatedAt = now
			q.jobs[id] = j
			return j, nil
		}
	}
	return jobs.Job{}, jobs.ErrNoJobAvailable
}

func (q *memoryQueue) Complete(_ context.Context, jobID string, workerID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok || j.Status != jobs.StatusProcessing || j.LockedBy == nil || *j.LockedBy != workerID {
		return jobs.ErrJobLeaseLost
	}
	j.Status = jobs.StatusDone
	j.LockedBy = nil
	j.LockedAt = nil
	j.LeaseExpiresAt = nil
	q.jobs[jobID] = j
	return nil
}

func (q *memoryQueue) FailOrRetry(_ context.Context, jobID string, workerID string, permanent bool, errMsg string, retryBase, retryMax time.Duration) (bool, jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok || j.Status != jobs.StatusProcessing || j.LockedBy == nil || *j.LockedBy != workerID {
		return false, jobs.Job{}, jobs.ErrJobLeaseLost
	}
	now := q.clk.Now()
	safe := jobs.SanitizeErrorMessage(errMsg)
	j.LastError = &safe
	j.LockedBy = nil
	j.LockedAt = nil
	j.LeaseExpiresAt = nil
	j.UpdatedAt = now
	if permanent || j.Attempts >= j.MaxAttempts {
		j.Status = jobs.StatusFailed
		q.jobs[jobID] = j
		return true, j, nil
	}
	j.Status = jobs.StatusQueued
	j.RunAt = now.Add(jobs.ComputeBackoff(j.Attempts, retryBase, retryMax))
	q.jobs[jobID] = j
	return false, j, nil
}

func (q *memoryQueue) ReapStuck(_ context.Context, _ int, retryBase, retryMax time.Duration) ([]jobs.ReapedJob, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clk.Now()
	var out []jobs.ReapedJob
	for id, j := range q.jobs {
		if j.Status == jobs.StatusProcessing && j.LeaseExpiresAt != nil && j.LeaseExpiresAt.Before(now) {
			j.LockedBy = nil
			j.LockedAt = nil
			j.LeaseExpiresAt = nil
			j.UpdatedAt = now
			exhausted := j.Attempts >= j.MaxAttempts
			if exhausted {
				j.Status = jobs.StatusFailed
			} else {
				j.Status = jobs.StatusQueued
				j.RunAt = now.Add(jobs.ComputeBackoff(j.Attempts, retryBase, retryMax))
			}
			q.jobs[id] = j
			out = append(out, jobs.ReapedJob{Job: j, Exhausted: exhausted})
		}
	}
	return out, nil
}

func (q *memoryQueue) GetByID(_ context.Context, jobID string) (jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok {
		return jobs.Job{}, jobs.ErrJobNotFound
	}
	return j, nil
}

// memoryWorkflowAndLoader implements ReportWorkflow and ReportLoader in memory for unit tests.
type memoryWorkflowAndLoader struct {
	mu       sync.Mutex
	reports  map[string]report.Report
	attempts []AttemptRecord
}

func newMemoryWorkflowAndLoader() *memoryWorkflowAndLoader {
	return &memoryWorkflowAndLoader{
		reports: make(map[string]report.Report),
	}
}

func (m *memoryWorkflowAndLoader) AddReport(rep report.Report) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reports[rep.ID] = rep
}

func (m *memoryWorkflowAndLoader) GetReport(id string) report.Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reports[id]
}

func (m *memoryWorkflowAndLoader) LoadReportForAnalysis(_ context.Context, reportID string) (ReportSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return ReportSnapshot{}, report.ErrReportNotFound
	}
	var loc string
	if rep.LocationNote != nil {
		loc = *rep.LocationNote
	}
	var refs []BeforePhotoRef
	for _, att := range rep.Attachments {
		if att.Kind == "BEFORE" {
			refs = append(refs, BeforePhotoRef{
				StorageKey: att.StorageKey,
				MimeType:   att.MimeType,
			})
		}
	}
	return ReportSnapshot{
		ID:             rep.ID,
		Description:    rep.Description,
		LocationNote:   loc,
		Status:         rep.Status,
		AIStatus:       rep.AIStatus,
		CategorySource: rep.CategorySource,
		PrioritySource: rep.PrioritySource,
		BeforePhotos:   refs,
	}, nil
}

func (m *memoryWorkflowAndLoader) MarkReportAIProcessing(_ context.Context, reportID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if ok && rep.Status == report.StatusSubmitted && rep.CategorySource == nil && rep.PrioritySource == nil {
		rep.AIStatus = report.AIStatusProcessing
		m.reports[reportID] = rep
	}
	return nil
}

func (m *memoryWorkflowAndLoader) SaveAnalysisAttempt(_ context.Context, rec AttemptRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, existing := range m.attempts {
		if existing.ReportID == rec.ReportID && existing.Attempt == rec.Attempt {
			m.attempts[i] = rec
			return nil
		}
	}
	m.attempts = append(m.attempts, rec)
	return nil
}

func (m *memoryWorkflowAndLoader) ApplyAIClassification(_ context.Context, in report.AIClassificationInput) (bool, report.Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[in.ReportID]
	if !ok {
		return false, report.Report{}, report.ErrReportNotFound
	}
	if rep.Status != report.StatusSubmitted || rep.CategorySource != nil || rep.PrioritySource != nil {
		return false, rep, nil
	}
	cat := in.LocationCategory
	prio := in.PriorityScore
	src := report.SourceAI
	sum := in.DamageSummary
	rsn := in.PriorityReason
	rep.LocationCategory = &cat
	rep.CategorySource = &src
	rep.PriorityScore = &prio
	rep.PrioritySource = &src
	rep.DamageSummary = &sum
	rep.PriorityReason = &rsn
	rep.Status = report.StatusDispatched
	rep.AIStatus = report.AIStatusCompleted
	m.reports[in.ReportID] = rep
	return true, rep, nil
}

func (m *memoryWorkflowAndLoader) MarkNeedsReview(_ context.Context, reportID string, _ string) (bool, report.Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return false, report.Report{}, report.ErrReportNotFound
	}
	if rep.Status != report.StatusSubmitted || rep.CategorySource != nil || rep.PrioritySource != nil {
		return false, rep, nil
	}
	rep.Status = report.StatusNeedsReview
	rep.AIStatus = report.AIStatusFailed
	rep.LocationCategory = nil
	rep.PriorityScore = nil
	m.reports[reportID] = rep
	return true, rep, nil
}

func TestRunnerUnitScenarios(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	clk := newAdjustableClock(time.Now().UTC())
	q := newMemoryQueue(clk)
	wf := newMemoryWorkflowAndLoader()

	// 1. Transient failure on attempt 1 -> retry succeeds on attempt 2
	t.Run("transient_failure_then_retry_succeeds", func(t *testing.T) {
		repID := "10000000-0000-4000-8000-000000000101"
		wf.AddReport(report.Report{
			ID:          repID,
			Description: "Proyektor ruang kuliah 201 tidak menyala sama sekali.",
			Status:      report.StatusSubmitted,
			AIStatus:    report.AIStatusPending,
		})
		_, job, _ := q.Enqueue(ctx, jobs.EnqueueInput{
			Type:        jobs.TypeAIAnalysis,
			Payload:     map[string]string{"report_id": repID},
			DedupeKey:   "ai:" + repID + ":1",
			MaxAttempts: 3,
		})

		callCount := 0
		flakyAnalyzer := funcAnalyzer{
			fn: func(ctx context.Context, in Input) (Result, error) {
				callCount++
				if callCount == 1 {
					return Result{}, errors.New("temporary network timeout")
				}
				return NewMockAnalyzer().Analyze(ctx, in)
			},
		}

		runner := NewRunner(q, wf, wf, flakyAnalyzer, nil, clk, logger, RunnerConfig{
			WorkerID:  "unit-worker-1",
			RetryBase: 10 * time.Second,
			RetryMax:  60 * time.Second,
		})

		// First attempt fails transiently -> job re-queued with 10s backoff
		processed, err := runner.ProcessNext(ctx)
		if err != nil || !processed {
			t.Fatalf("attempt 1: processed=%v err=%v", processed, err)
		}
		j1, _ := q.GetByID(ctx, job.ID)
		if j1.Status != jobs.StatusQueued || j1.Attempts != 1 {
			t.Fatalf("expected job re-queued after attempt 1, got %+v", j1)
		}

		// Advance clock past 10s backoff -> attempt 2 succeeds
		clk.Advance(11 * time.Second)
		processed, err = runner.ProcessNext(ctx)
		if err != nil || !processed {
			t.Fatalf("attempt 2: processed=%v err=%v", processed, err)
		}
		j2, _ := q.GetByID(ctx, job.ID)
		if j2.Status != jobs.StatusDone || j2.Attempts != 2 {
			t.Fatalf("expected job DONE after attempt 2, got %+v", j2)
		}
		updatedRep := wf.GetReport(repID)
		if updatedRep.Status != report.StatusDispatched || updatedRep.LocationCategory == nil || *updatedRep.LocationCategory != report.CategoryClassroom {
			t.Fatalf("expected report DISPATCHED as CLASSROOM, got %+v", updatedRep)
		}
	})

	// 2. Invalid analyzer output exhausts retries -> report enters NEEDS_REVIEW with NULL priority (no default 3)
	t.Run("invalid_output_exhausts_retries_and_marks_needs_review_without_default_priority", func(t *testing.T) {
		repID := "10000000-0000-4000-8000-000000000102"
		wf.AddReport(report.Report{
			ID:          repID,
			Description: "AC ruang kuliah 102 rusak.",
			Status:      report.StatusSubmitted,
			AIStatus:    report.AIStatusPending,
		})
		_, job, _ := q.Enqueue(ctx, jobs.EnqueueInput{
			Type:        jobs.TypeAIAnalysis,
			Payload:     map[string]string{"report_id": repID},
			DedupeKey:   "ai:" + repID + ":1",
			MaxAttempts: 2,
		})

		badOutputAnalyzer := funcAnalyzer{
			fn: func(_ context.Context, _ Input) (Result, error) {
				return Result{
					LocationCategory: "INVALID_CATEGORY",
					PriorityScore:    99,
					DamageSummary:    "bad",
					PriorityReason:   "bad",
				}, nil
			},
		}

		runner := NewRunner(q, wf, wf, badOutputAnalyzer, nil, clk, logger, RunnerConfig{
			WorkerID:  "unit-worker-2",
			RetryBase: 5 * time.Second,
			RetryMax:  30 * time.Second,
		})

		_, _ = runner.ProcessNext(ctx)
		clk.Advance(6 * time.Second)
		_, _ = runner.ProcessNext(ctx)

		finalJob, _ := q.GetByID(ctx, job.ID)
		if finalJob.Status != jobs.StatusFailed || finalJob.Attempts != 2 {
			t.Fatalf("expected job FAILED after 2 attempts, got %+v", finalJob)
		}
		rep := wf.GetReport(repID)
		if rep.Status != report.StatusNeedsReview || rep.AIStatus != report.AIStatusFailed {
			t.Fatalf("expected report NEEDS_REVIEW + FAILED, got %+v", rep)
		}
		if rep.LocationCategory != nil || rep.PriorityScore != nil {
			t.Fatalf("NEEDS_REVIEW must not set default priority 3; got cat=%v prio=%v", rep.LocationCategory, rep.PriorityScore)
		}
	})

	// 3. Panic inside Analyzer is recovered without crashing worker and transitions job safely
	t.Run("analyzer_panic_recovered_safely_and_graceful_shutdown", func(t *testing.T) {
		repID := "10000000-0000-4000-8000-000000000103"
		wf.AddReport(report.Report{
			ID:          repID,
			Description: "Lampu koridor mati.",
			Status:      report.StatusSubmitted,
			AIStatus:    report.AIStatusPending,
		})
		_, job, _ := q.Enqueue(ctx, jobs.EnqueueInput{
			Type:        jobs.TypeAIAnalysis,
			Payload:     map[string]string{"report_id": repID},
			DedupeKey:   "ai:" + repID + ":1",
			MaxAttempts: 1,
		})

		panicAnalyzer := funcAnalyzer{
			fn: func(_ context.Context, _ Input) (Result, error) {
				panic("simulated unexpected panic inside analyzer")
			},
		}

		runner := NewRunner(q, wf, wf, panicAnalyzer, nil, clk, logger, RunnerConfig{
			WorkerID:     "unit-worker-panic",
			PollInterval: 20 * time.Millisecond,
		})

		runCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
		defer cancel()
		runner.RunAIRunnerLoop(runCtx) // Must exit cleanly on context cancellation without crashing

		finalJob, _ := q.GetByID(ctx, job.ID)
		if finalJob.Status != jobs.StatusFailed {
			t.Fatalf("expected job FAILED after panic on max_attempts=1, got %+v", finalJob)
		}
		rep := wf.GetReport(repID)
		if rep.Status != report.StatusNeedsReview {
			t.Fatalf("expected report transitioned to NEEDS_REVIEW after panic exhaustion, got %+v", rep)
		}
	})
}

func TestWorkerAIRunnerPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL worker AI runner integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL AI runner test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL AI runner test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_ai_runner_" + hex.EncodeToString(rnd[:])

	if _, err := adminDB.Pool().Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schemaName)); err != nil {
		adminDB.Close()
		t.Fatalf("create isolated schema %s: %v", schemaName, err)
	}

	sep := "?"
	if strings.Contains(dbURL, "?") {
		sep = "&"
	}
	scopedDB, err := database.Open(ctx, dbURL+sep+"search_path="+schemaName)
	if err != nil {
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
		t.Fatalf("open scoped DB: %v", err)
	}
	defer func() {
		scopedDB.Close()
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
	}()

	migrator, err := database.NewMigratorFromFS(scopedDB.Pool(), migrations.Files)
	if err != nil {
		t.Fatalf("NewMigratorFromFS: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatalf("migrator.Up: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	clk := newAdjustableClock(time.Now().UTC())
	uploadDir := t.TempDir()
	localStore, err := storage.NewLocalStorage(uploadDir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}

	authRepo := auth.NewRepository(scopedDB.Pool())
	repRepo := report.NewRepository(scopedDB)
	repSvc := report.NewService(repRepo, localStore, clk, report.DefaultSLAPolicy(), 5*1024*1024, 3)
	jobRepo := jobs.NewRepository(scopedDB, clk)
	analysisRepo := NewRepository(scopedDB)

	passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)
	reporter, _ := authRepo.CreateUser(ctx, "rep.ai@campus.local", string(passHash), "Pelapor AI", auth.RoleReporter)
	adminUser, _ := authRepo.CreateUser(ctx, "admin.ai@campus.local", string(passHash), "Admin AI", auth.RoleAdmin)

	// 1. Two worker instances race for one report's AI_ANALYSIS job -> exactly one processes it -> report becomes DISPATCHED
	t.Run("1_two_workers_race_and_process_report_with_mock_analyzer", func(t *testing.T) {
		locNote := "Gedung TULT Lantai 3 Ruang 3.04"
		createdRep, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "Proyektor ruang kuliah 3.04 mati total saat perkuliahan dimulai.",
			LocationNote: &locNote,
			Photos: []report.IncomingAttachment{
				{
					OriginalFilename: "proyektor.jpg",
					Reader:           bytes.NewReader([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}),
				},
			},
		})
		if err != nil {
			t.Fatalf("repSvc.Create: %v", err)
		}

		runner1 := NewRunner(jobRepo, analysisRepo, repSvc, NewMockAnalyzer(), localStore, clk, logger, RunnerConfig{
			WorkerID: "pg-worker-1",
		})
		runner2 := NewRunner(jobRepo, analysisRepo, repSvc, NewMockAnalyzer(), localStore, clk, logger, RunnerConfig{
			WorkerID: "pg-worker-2",
		})

		startCh := make(chan struct{})
		processed := make([]bool, 2)
		var wg sync.WaitGroup
		for i, r := range []*Runner{runner1, runner2} {
			wg.Add(1)
			go func(idx int, rn *Runner) {
				defer wg.Done()
				<-startCh
				p, err := rn.ProcessNext(ctx)
				if err != nil {
					t.Errorf("runner %d ProcessNext err: %v", idx+1, err)
				}
				processed[idx] = p
			}(i, r)
		}
		close(startCh)
		wg.Wait()

		if (processed[0] && processed[1]) || (!processed[0] && !processed[1]) {
			t.Fatalf("expected exactly one worker to claim and process the job, got worker1=%v worker2=%v", processed[0], processed[1])
		}

		updatedRep, err := repSvc.GetByID(ctx, adminUser, createdRep.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if updatedRep.Status != report.StatusDispatched || updatedRep.AIStatus != report.AIStatusCompleted {
			t.Fatalf("expected DISPATCHED + COMPLETED, got status=%s ai_status=%s", updatedRep.Status, updatedRep.AIStatus)
		}
		if updatedRep.LocationCategory == nil || *updatedRep.LocationCategory != report.CategoryClassroom ||
			updatedRep.PriorityScore == nil || *updatedRep.PriorityScore != 4 {
			t.Fatalf("expected CLASSROOM P4 from MockAnalyzer, got %+v", updatedRep.Classification)
		}
	})

	// 2. Stale AI result arriving after manual Admin classification in PostgreSQL does NOT overwrite Admin decision
	t.Run("2_stale_ai_result_does_not_overwrite_admin_manual_classification", func(t *testing.T) {
		locNote := "Jalan Utama Kampus"
		createdRep, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "Jalan berlubang di depan gedung perpustakaan.",
			LocationNote: &locNote,
			Photos: []report.IncomingAttachment{
				{
					OriginalFilename: "jalan.mp4",
					Reader: bytes.NewReader([]byte{
						0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm',
						0x00, 0x00, 0x02, 0x00, 'i', 's', 'o', 'm', 'm', 'p', '4', '2',
						0x00, 0x00, 0x00, 0x10, 'm', 'd', 'a', 't', 1, 2, 3, 4, 5, 6, 7, 8,
					}),
				},
			},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		// Admin manually classifies the report while the AI job is in-flight (during Analyze callback)
		adminInterveningAnalyzer := funcAnalyzer{
			fn: func(ctx context.Context, in Input) (Result, error) {
				// Admin sets PUBLIC_INFRASTRUCTURE P1 while AI is analyzing
				_, err := repSvc.AdminSetClassification(ctx, adminUser, report.AdminClassificationInput{
					ReportID:         in.ReportID,
					LocationCategory: report.CategoryPublicInfrastructure,
					PriorityScore:    1,
					Reason:           "Penetapan manual admin sebelum AI selesai.",
				})
				if err != nil {
					t.Errorf("AdminSetClassification mid-flight: %v", err)
				}
				// AI returns CLASSROOM P5 (which is stale and must NOT overwrite Admin's PUBLIC_INFRASTRUCTURE P1)
				return Result{
					Provider:         ProviderMock,
					PromptVersion:    DefaultPromptVersion,
					LocationCategory: report.CategoryClassroom,
					PriorityScore:    5,
					DamageSummary:    "Stale AI summary trying to overwrite admin",
					PriorityReason:   "Stale AI reason trying to overwrite admin",
				}, nil
			},
		}

		runner := NewRunner(jobRepo, analysisRepo, repSvc, adminInterveningAnalyzer, localStore, clk, logger, RunnerConfig{
			WorkerID: "pg-worker-stale",
		})
		processed, err := runner.ProcessNext(ctx)
		if err != nil || !processed {
			t.Fatalf("ProcessNext: processed=%v err=%v", processed, err)
		}

		finalRep, err := repSvc.GetByID(ctx, adminUser, createdRep.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if *finalRep.LocationCategory != report.CategoryPublicInfrastructure || *finalRep.PriorityScore != 1 || *finalRep.CategorySource != report.SourceAdmin {
			t.Fatalf("stale AI result overwrote Admin manual classification! got %+v", finalRep.Classification)
		}
	})

	// 3. Worker crashes while job is PROCESSING (at max_attempts) -> Reaper recovers job and moves report to NEEDS_REVIEW
	t.Run("3_worker_crash_in_processing_recovered_by_reaper_to_needs_review", func(t *testing.T) {
		locNote := "Toilet Gedung C Lantai 2"
		createdRep, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "Pintu bilik toilet umum gedung C lepas dari engselnya.",
			LocationNote: &locNote,
			Photos: []report.IncomingAttachment{
				{
					OriginalFilename: "pintu.jpg",
					Reader:           bytes.NewReader([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}),
				},
			},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		// Set max_attempts = 1 on this job so when the crashed worker's lease expires, Reaper exhausts it
		_, err = scopedDB.Pool().Exec(ctx, `
			UPDATE jobs SET max_attempts = 1 WHERE dedupe_key = $1
		`, "ai:"+createdRep.ID+":1")
		if err != nil {
			t.Fatalf("update max_attempts: %v", err)
		}

		// Simulate worker claiming the job and crashing before completion
		claimed, err := jobRepo.ClaimNext(ctx, jobs.TypeAIAnalysis, "crashed-worker", 20*time.Second)
		if err != nil {
			t.Fatalf("ClaimNext: %v", err)
		}

		// Advance clock past 20s lease
		clk.Advance(25 * time.Second)

		runner := NewRunner(jobRepo, analysisRepo, repSvc, NewMockAnalyzer(), localStore, clk, logger, RunnerConfig{
			WorkerID: "pg-reaper-worker",
		})
		reapedCount, err := runner.ReapOnce(ctx)
		if err != nil || reapedCount != 1 {
			t.Fatalf("ReapOnce: count=%d err=%v", reapedCount, err)
		}

		reapedJob, _ := jobRepo.GetByID(ctx, claimed.ID)
		if reapedJob.Status != jobs.StatusFailed {
			t.Fatalf("expected reaped job status FAILED, got %s", reapedJob.Status)
		}

		finalRep, err := repSvc.GetByID(ctx, adminUser, createdRep.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if finalRep.Status != report.StatusNeedsReview || finalRep.AIStatus != report.AIStatusFailed {
			t.Fatalf("expected report transitioned to NEEDS_REVIEW + FAILED by reaper, got status=%s ai_status=%s", finalRep.Status, finalRep.AIStatus)
		}
		if finalRep.LocationCategory != nil || finalRep.PriorityScore != nil {
			t.Fatalf("NEEDS_REVIEW must have NULL category and priority, got %+v", finalRep.Classification)
		}
	})

	// 4. Permanent failure (ErrMissingAPIKey / HTTP 401-403 ErrProviderAuth) immediately marks job FAILED
	// without retries, transitions report to NEEDS_REVIEW, and keeps worker healthy for the next job.
	t.Run("4_permanent_auth_or_missing_key_immediately_fails_to_needs_review_and_worker_continues", func(t *testing.T) {
		locNote := "Gedung TULT Ruang 0501"
		validJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
		repPerm, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "Lampu proyektor ruang kelas mati sejak pagi hari.",
			LocationNote: &locNote,
			Photos: []report.IncomingAttachment{
				{OriginalFilename: "perm.jpg", Reader: bytes.NewReader(validJPEG)},
			},
		})
		if err != nil {
			t.Fatalf("Create repPerm: %v", err)
		}
		repNext, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "Proyektor ruang kuliah 0502 mati total saat kuliah berlangsung.",
			LocationNote: &locNote,
			Photos: []report.IncomingAttachment{
				{OriginalFilename: "next.jpg", Reader: bytes.NewReader(validJPEG)},
			},
		})
		if err != nil {
			t.Fatalf("Create repNext: %v", err)
		}

		permThenMock := funcAnalyzer{
			fn: func(ctx context.Context, in Input) (Result, error) {
				if in.ReportID == repPerm.ID {
					return Result{}, fmt.Errorf("%w: HTTP 401 unauthorized", ErrProviderAuth)
				}
				return NewMockAnalyzer().Analyze(ctx, in)
			},
		}

		runner := NewRunner(jobRepo, analysisRepo, repSvc, permThenMock, localStore, clk, logger, RunnerConfig{
			WorkerID:      "pg-worker-perm",
			Provider:      ProviderGemini,
			Model:         DefaultGeminiModel,
			PromptVersion: DefaultGeminiPromptVersion,
			RetryBase:     10 * time.Second,
			RetryMax:      60 * time.Second,
		})

		// First job: permanent failure on attempt 1 (despite max_attempts = 3)
		if processed, err := runner.ProcessNext(ctx); err != nil || !processed {
			t.Fatalf("ProcessNext repPerm: processed=%v err=%v", processed, err)
		}

		var jobStatus string
		var jobAttempts int
		var lockedBy *string
		if err := scopedDB.Pool().QueryRow(ctx, `
			SELECT status, attempts, locked_by FROM jobs WHERE dedupe_key = $1
		`, "ai:"+repPerm.ID+":1").Scan(&jobStatus, &jobAttempts, &lockedBy); err != nil {
			t.Fatalf("query job perm: %v", err)
		}
		if jobStatus != jobs.StatusFailed || jobAttempts != 1 || lockedBy != nil {
			t.Fatalf("expected permanent FAILED at attempt 1 with nil lock, got status=%s attempts=%d locked_by=%v",
				jobStatus, jobAttempts, lockedBy)
		}

		gotPerm, err := repSvc.GetByID(ctx, adminUser, repPerm.ID)
		if err != nil {
			t.Fatalf("GetByID repPerm: %v", err)
		}
		if gotPerm.Status != report.StatusNeedsReview || gotPerm.LocationCategory != nil || gotPerm.PriorityScore != nil {
			t.Fatalf("expected repPerm NEEDS_REVIEW with NULL classification, got status=%s class=%+v",
				gotPerm.Status, gotPerm.Classification)
		}

		// Second job: worker stays alive and processes next job to DISPATCHED
		if processed, err := runner.ProcessNext(ctx); err != nil || !processed {
			t.Fatalf("ProcessNext repNext: processed=%v err=%v", processed, err)
		}
		gotNext, err := repSvc.GetByID(ctx, adminUser, repNext.ID)
		if err != nil {
			t.Fatalf("GetByID repNext: %v", err)
		}
		if gotNext.Status != report.StatusDispatched {
			t.Fatalf("expected repNext DISPATCHED, got %s", gotNext.Status)
		}
	})

	// 5. HTTP 429 RetryAfterError schedules PostgreSQL jobs.run_at >= now + RetryAfter
	t.Run("5_rate_limit_retry_after_schedules_exact_run_at_in_postgres", func(t *testing.T) {
		locNote := "Koridor Gedung B"
		validJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
		repRL, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "Lampu koridor gedung B padam satu titik di dekat tangga.",
			LocationNote: &locNote,
			Photos: []report.IncomingAttachment{
				{OriginalFilename: "rl.jpg", Reader: bytes.NewReader(validJPEG)},
			},
		})
		if err != nil {
			t.Fatalf("Create repRL: %v", err)
		}

		rlAnalyzer := funcAnalyzer{
			fn: func(ctx context.Context, in Input) (Result, error) {
				return Result{}, &RetryAfterError{
					RetryAfter: 50 * time.Second,
					Err:        fmt.Errorf("%w: HTTP 429", ErrRateLimited),
				}
			},
		}

		startNow := clk.Now()
		runner := NewRunner(jobRepo, analysisRepo, repSvc, rlAnalyzer, localStore, clk, logger, RunnerConfig{
			WorkerID:  "pg-worker-429",
			Provider:  ProviderGemini,
			Model:     DefaultGeminiModel,
			RetryBase: 10 * time.Second,
			RetryMax:  120 * time.Second,
		})
		if processed, err := runner.ProcessNext(ctx); err != nil || !processed {
			t.Fatalf("ProcessNext repRL: processed=%v err=%v", processed, err)
		}

		var runAt time.Time
		var status string
		if err := scopedDB.Pool().QueryRow(ctx, `
			SELECT status, run_at FROM jobs WHERE dedupe_key = $1
		`, "ai:"+repRL.ID+":1").Scan(&status, &runAt); err != nil {
			t.Fatalf("query job rl: %v", err)
		}
		wantRunAt := startNow.Add(50 * time.Second)
		diff := runAt.Sub(wantRunAt)
		if diff < 0 {
			diff = -diff
		}
		if status != jobs.StatusQueued || diff > time.Millisecond {
			t.Fatalf("expected QUEUED at %s (±1ms), got status=%s run_at=%s", wantRunAt, status, runAt)
		}
	})
}

func TestRunnerFiltersOutVideoAttachmentsUnit(t *testing.T) {
	ctx := context.Background()
	clk := newAdjustableClock(time.Now().UTC())
	queue := newMemoryQueue(clk)
	mem := newMemoryWorkflowAndLoader()

	uploadDir := t.TempDir()
	localStore, err := storage.NewLocalStorage(uploadDir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}
	jpegData := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
	if err := localStore.Put(ctx, "before/photo-1.jpg", bytes.NewReader(jpegData)); err != nil {
		t.Fatalf("Put photo: %v", err)
	}
	// Intentionally do NOT write before/video-1.mp4 on disk: if Runner tried to open it, the job would fail!

	repID := "11111111-2222-4333-8444-555555555555"
	loc := "Gedung TULT Ruang 0304"
	mem.AddReport(report.Report{
		ID:           repID,
		Description:  "Proyektor ruang kuliah mati dan kabel HDMI terkelupas.",
		LocationNote: &loc,
		Status:       report.StatusSubmitted,
		AIStatus:     report.AIStatusPending,
		Attachments: []attachment.Attachment{
			{ID: "att-1", Kind: attachment.KindBefore, StorageKey: "before/photo-1.jpg", MimeType: attachment.MimeJPEG},
			{ID: "att-2", Kind: attachment.KindBefore, StorageKey: "before/video-1.mp4", MimeType: attachment.MimeMP4},
		},
	})
	_, _, _ = queue.Enqueue(ctx, jobs.EnqueueInput{
		Type:        jobs.TypeAIAnalysis,
		Payload:     map[string]string{"report_id": repID},
		DedupeKey:   "ai:" + repID + ":1",
		MaxAttempts: 3,
	})

	var receivedPhotos []PhotoInput
	spyAnalyzer := funcAnalyzer{
		fn: func(ctx context.Context, in Input) (Result, error) {
			receivedPhotos = append([]PhotoInput(nil), in.Photos...)
			return NewMockAnalyzer().Analyze(ctx, in)
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	runner := NewRunner(queue, mem, mem, spyAnalyzer, localStore, clk, logger, RunnerConfig{
		WorkerID: "unit-video-skip-worker",
	})

	processed, err := runner.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessNext: processed=%v err=%v", processed, err)
	}
	if len(receivedPhotos) != 1 || receivedPhotos[0].MimeType != attachment.MimeJPEG {
		t.Fatalf("expected Analyzer to receive ONLY 1 image/jpeg attachment, got %d (%+v)", len(receivedPhotos), receivedPhotos)
	}
	if got := mem.GetReport(repID); got.Status != report.StatusDispatched {
		t.Fatalf("expected report DISPATCHED, got %s", got.Status)
	}
}
