package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ilapor/backend/internal/platform/database"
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

func TestComputeBackoffAndSanitizeError(t *testing.T) {
	base := 10 * time.Second
	max := 120 * time.Second

	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 1, want: 10 * time.Second},
		{attempt: 2, want: 20 * time.Second},
		{attempt: 3, want: 40 * time.Second},
		{attempt: 4, want: 80 * time.Second},
		{attempt: 5, want: 120 * time.Second},
		{attempt: 9, want: 120 * time.Second},
	}
	for _, tt := range tests {
		if got := ComputeBackoff(tt.attempt, base, max); got != tt.want {
			t.Errorf("ComputeBackoff(%d) = %s, want %s", tt.attempt, got, tt.want)
		}
	}

	if got := SanitizeErrorMessage("failed connecting to postgres://ilapor:secret@db:5432/ilapor"); strings.Contains(got, "postgres://") {
		t.Fatalf("SanitizeErrorMessage leaked connection string: %q", got)
	}
	if got := SanitizeErrorMessage("request failed with key=AIzaSyTestSecretKey123"); strings.Contains(got, "AIzaSy") {
		t.Fatalf("SanitizeErrorMessage leaked Gemini API key: %q", got)
	}
}

func TestJobQueuePostgresIntegrationAndConcurrency(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL job queue integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL job queue test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL job queue test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_jobs_" + hex.EncodeToString(rnd[:])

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

	clk := newAdjustableClock(time.Now().UTC())
	repo := NewRepository(scopedDB, clk)

	// 1. Job deduplication based on dedupe_key
	t.Run("1_job_deduplication_by_dedupe_key", func(t *testing.T) {
		created1, job1, err := repo.Enqueue(ctx, EnqueueInput{
			Type:        TypeAIAnalysis,
			Payload:     map[string]string{"report_id": "10000000-0000-4000-8000-000000000001"},
			DedupeKey:   "ai:10000000-0000-4000-8000-000000000001:1",
			MaxAttempts: 3,
		})
		if err != nil || !created1 {
			t.Fatalf("first Enqueue: created=%v err=%v", created1, err)
		}

		created2, job2, err := repo.Enqueue(ctx, EnqueueInput{
			Type:        TypeAIAnalysis,
			Payload:     map[string]string{"report_id": "10000000-0000-4000-8000-000000000001"},
			DedupeKey:   "ai:10000000-0000-4000-8000-000000000001:1",
			MaxAttempts: 3,
		})
		if err != nil || created2 {
			t.Fatalf("duplicate Enqueue should return created=false, got created=%v err=%v", created2, err)
		}
		if job1.ID != job2.ID {
			t.Fatalf("expected identical job ID on deduplicated enqueue: %s vs %s", job1.ID, job2.ID)
		}
	})

	// 2. Two workers race to claim the same job -> FOR UPDATE SKIP LOCKED ensures only one wins
	t.Run("2_two_workers_race_for_same_job_only_one_claims", func(t *testing.T) {
		startCh := make(chan struct{})
		type claimRes struct {
			job Job
			err error
		}
		results := make([]claimRes, 2)
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startCh
				j, err := repo.ClaimNext(ctx, TypeAIAnalysis, fmt.Sprintf("worker-%d", idx+1), 60*time.Second)
				results[idx] = claimRes{job: j, err: err}
			}(i)
		}
		close(startCh)
		wg.Wait()

		var winnerWorker string
		var claimedJob Job
		wins := 0
		noJobs := 0
		for i, res := range results {
			if res.err == nil {
				wins++
				winnerWorker = fmt.Sprintf("worker-%d", i+1)
				claimedJob = res.job
			} else if errors.Is(res.err, ErrNoJobAvailable) {
				noJobs++
			} else {
				t.Fatalf("unexpected claim error: %v", res.err)
			}
		}
		if wins != 1 || noJobs != 1 {
			t.Fatalf("expected 1 winner and 1 ErrNoJobAvailable, got wins=%d noJobs=%d", wins, noJobs)
		}
		if claimedJob.Status != StatusProcessing || claimedJob.Attempts != 1 {
			t.Fatalf("unexpected claimed job state: %+v", claimedJob)
		}

		// Wrong worker cannot complete the job (fencing check)
		if err := repo.Complete(ctx, claimedJob.ID, "wrong-worker"); !errors.Is(err, ErrJobLeaseLost) {
			t.Fatalf("expected ErrJobLeaseLost when wrong worker completes job, got %v", err)
		}
		if err := repo.Complete(ctx, claimedJob.ID, winnerWorker); err != nil {
			t.Fatalf("winner Complete failed: %v", err)
		}
	})

	// 3. Retry with exponential backoff & max_attempts exhaustion + stuck PROCESSING job recovery (ReapStuck)
	t.Run("3_retry_backoff_exhaustion_and_stuck_job_reaper", func(t *testing.T) {
		_, job, err := repo.Enqueue(ctx, EnqueueInput{
			Type:        TypeAIAnalysis,
			Payload:     map[string]string{"report_id": "10000000-0000-4000-8000-000000000002"},
			DedupeKey:   "ai:10000000-0000-4000-8000-000000000002:1",
			MaxAttempts: 2,
		})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		// Attempt 1 claimed by worker-crash, then worker crashes (lease expires after 30s)
		claimed1, err := repo.ClaimNext(ctx, TypeAIAnalysis, "worker-crash", 30*time.Second)
		if err != nil || claimed1.ID != job.ID || claimed1.Attempts != 1 {
			t.Fatalf("ClaimNext attempt 1: %+v err=%v", claimed1, err)
		}

		// Advance clock past lease expiry (35s) and run ReapStuck -> should re-queue to QUEUED with backoff (10s)
		clk.Advance(35 * time.Second)
		reaped, err := repo.ReapStuck(ctx, 10, 10*time.Second, 60*time.Second)
		if err != nil || len(reaped) != 1 {
			t.Fatalf("ReapStuck attempt 1: len=%d err=%v", len(reaped), err)
		}
		if reaped[0].Exhausted || reaped[0].Job.Status != StatusQueued {
			t.Fatalf("expected reaped job to be re-queued (Exhausted=false), got %+v", reaped[0])
		}

		// Advance clock past backoff (15s) so attempt 2 can be claimed
		clk.Advance(15 * time.Second)
		claimed2, err := repo.ClaimNext(ctx, TypeAIAnalysis, "worker-2", 30*time.Second)
		if err != nil || claimed2.Attempts != 2 {
			t.Fatalf("ClaimNext attempt 2: %+v err=%v", claimed2, err)
		}

		// Fail attempt 2 (which is max_attempts=2) -> transitions to FAILED (exhausted=true)
		exhausted, failedJob, err := repo.FailOrRetry(ctx, claimed2.ID, "worker-2", false, "permanent failure on attempt 2", 10*time.Second, 60*time.Second)
		if err != nil || !exhausted || failedJob.Status != StatusFailed {
			t.Fatalf("expected exhausted=true and StatusFailed, got exhausted=%v job=%+v err=%v", exhausted, failedJob, err)
		}
	})
}
