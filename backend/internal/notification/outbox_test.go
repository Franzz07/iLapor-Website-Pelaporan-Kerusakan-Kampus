package notification

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ilapor/backend/internal/platform/database"
	"ilapor/backend/migrations"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fakeSender struct {
	fn func(ctx context.Context, n Notification) (int64, time.Duration, bool, error)
}

func (f fakeSender) Send(ctx context.Context, n Notification) (int64, time.Duration, bool, error) {
	return f.fn(ctx, n)
}

type memOutboxStore struct {
	mu       sync.Mutex
	items    map[string]Notification
	byDedupe map[string]string
	clk      *fakeClock
}

func newMemOutboxStore(clk *fakeClock) *memOutboxStore {
	return &memOutboxStore{
		items:    make(map[string]Notification),
		byDedupe: make(map[string]string),
		clk:      clk,
	}
}

func (m *memOutboxStore) Enqueue(_ context.Context, in EnqueueInput) (bool, Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, exists := m.byDedupe[in.DedupeKey]; exists {
		return false, m.items[id], nil
	}
	maxAtt := in.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 5
	}
	nextAt := in.NextAttemptAt
	if nextAt.IsZero() {
		nextAt = m.clk.Now()
	}
	n := Notification{
		ID:              fmt.Sprintf("n-%d", len(m.items)+1),
		ReportID:        in.ReportID,
		EventType:       in.EventType,
		Channel:         in.Channel,
		RecipientChatID: in.RecipientChatID,
		DedupeKey:       in.DedupeKey,
		Status:          StatusPending,
		MaxAttempts:     maxAtt,
		NextAttemptAt:   nextAt,
		CreatedAt:       m.clk.Now(),
	}
	m.items[n.ID] = n
	m.byDedupe[n.DedupeKey] = n.ID
	return true, n, nil
}

func (m *memOutboxStore) ClaimNext(_ context.Context, channel, workerID string, lease time.Duration) (Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	for id, n := range m.items {
		if n.Status == StatusPending && n.Channel == channel && !n.NextAttemptAt.After(now) {
			exp := now.Add(lease)
			w := workerID
			n.Status = StatusSending
			n.LockedBy = &w
			n.LeaseExpiresAt = &exp
			n.Attempts++
			m.items[id] = n
			return n, nil
		}
	}
	return Notification{}, ErrNoNotificationAvailable
}

func (m *memOutboxStore) MarkSent(_ context.Context, id, workerID string, telegramMessageID *int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.items[id]
	if !ok || n.Status != StatusSending || n.LockedBy == nil || *n.LockedBy != workerID {
		return ErrLeaseLost
	}
	now := m.clk.Now()
	n.Status = StatusSent
	n.SentAt = &now
	n.TelegramMessageID = telegramMessageID
	n.LockedBy = nil
	n.LeaseExpiresAt = nil
	m.items[id] = n
	return nil
}

func (m *memOutboxStore) FailOrRetry(_ context.Context, id, workerID string, permanent bool, errMsg string, retryAfter, retryBase, retryMax time.Duration) (bool, Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.items[id]
	if !ok || n.Status != StatusSending || n.LockedBy == nil || *n.LockedBy != workerID {
		return false, Notification{}, ErrLeaseLost
	}
	n.LockedBy = nil
	n.LeaseExpiresAt = nil
	n.LastError = &errMsg
	if permanent || n.Attempts >= n.MaxAttempts {
		n.Status = StatusFailed
		m.items[id] = n
		return true, n, nil
	}
	backoff := retryBase
	if retryAfter > backoff {
		backoff = retryAfter
	}
	n.Status = StatusPending
	n.NextAttemptAt = m.clk.Now().Add(backoff)
	m.items[id] = n
	return false, n, nil
}

func (m *memOutboxStore) ReapStuck(_ context.Context, _ int, retryBase, _ time.Duration) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	count := 0
	for id, n := range m.items {
		if n.Status == StatusSending && n.LeaseExpiresAt != nil && n.LeaseExpiresAt.Before(now) {
			n.LockedBy = nil
			n.LeaseExpiresAt = nil
			if n.Attempts >= n.MaxAttempts {
				n.Status = StatusFailed
			} else {
				n.Status = StatusPending
				n.NextAttemptAt = now.Add(retryBase)
			}
			m.items[id] = n
			count++
		}
	}
	return count, nil
}

func (m *memOutboxStore) ListSentTelegramByReport(_ context.Context, reportID string) ([]Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Notification
	for _, n := range m.items {
		if n.ReportID != nil && *n.ReportID == reportID && n.Status == StatusSent && n.TelegramMessageID != nil {
			out = append(out, n)
		}
	}
	return out, nil
}

func TestOutboxRunnerRetryDedupeAndRecovery(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)}
	store := newMemOutboxStore(clk)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	chatID := int64(-10012345)
	created1, n1, err := store.Enqueue(context.Background(), EnqueueInput{
		EventType:       EventReportDispatched,
		Channel:         ChannelTelegram,
		RecipientChatID: &chatID,
		Payload:         map[string]string{"ticket_code": "ILP-000001"},
		DedupeKey:       "dispatch:rep-1:CLASSROOM:p4:1:-10012345",
		MaxAttempts:     3,
	})
	if err != nil || !created1 {
		t.Fatalf("first enqueue: created=%v err=%v", created1, err)
	}
	created2, n2, err := store.Enqueue(context.Background(), EnqueueInput{
		EventType:       EventReportDispatched,
		Channel:         ChannelTelegram,
		RecipientChatID: &chatID,
		Payload:         map[string]string{"ticket_code": "ILP-000001"},
		DedupeKey:       "dispatch:rep-1:CLASSROOM:p4:1:-10012345",
		MaxAttempts:     3,
	})
	if err != nil || created2 || n2.ID != n1.ID {
		t.Fatalf("duplicate enqueue must dedupe: created=%v id=%s want=%s err=%v", created2, n2.ID, n1.ID, err)
	}

	calls := 0
	runner := NewRunner(store, fakeSender{
		fn: func(_ context.Context, n Notification) (int64, time.Duration, bool, error) {
			calls++
			if calls == 1 {
				// Simulate transient Telegram rate limit with raw token URL to verify sanitization
				return 0, 30 * time.Second, false, errors.New("Post \"https://api.telegram.org/bot12345678:SUPERSECRET/sendMessage\": 429 too many requests")
			}
			return 9876, 0, false, nil
		},
	}, logger, RunnerConfig{
		WorkerID:  "w-1",
		RetryBase: 5 * time.Second,
		RetryMax:  60 * time.Second,
	})

	// Attempt 1 fails transiently -> requeued with Retry-After 30s and scrubbed error
	processed, err := runner.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("attempt 1: processed=%v err=%v", processed, err)
	}
	after1 := store.items[n1.ID]
	if after1.Status != StatusPending || after1.Attempts != 1 {
		t.Fatalf("after attempt 1: status=%s attempts=%d", after1.Status, after1.Attempts)
	}
	if after1.LastError != nil && strings.Contains(*after1.LastError, "SUPERSECRET") {
		t.Fatalf("last_error leaked bot token: %s", *after1.LastError)
	}
	if strings.Contains(logBuf.String(), "SUPERSECRET") {
		t.Fatalf("log leaked bot token: %s", logBuf.String())
	}

	// Too early before Retry-After elapses -> no item ready
	clk.Advance(10 * time.Second)
	processed, err = runner.ProcessNext(context.Background())
	if err != nil || processed {
		t.Fatalf("should wait for Retry-After, got processed=%v err=%v", processed, err)
	}

	// Advance past Retry-After -> attempt 2 succeeds and records telegram_message_id
	clk.Advance(25 * time.Second)
	processed, err = runner.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("attempt 2: processed=%v err=%v", processed, err)
	}
	after2 := store.items[n1.ID]
	if after2.Status != StatusSent || after2.TelegramMessageID == nil || *after2.TelegramMessageID != 9876 {
		t.Fatalf("after attempt 2: status=%s msgID=%v", after2.Status, after2.TelegramMessageID)
	}
}

func TestOutboxPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL outbox integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL outbox test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL outbox test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_outbox_" + hex.EncodeToString(rnd[:])
	if _, err := adminDB.Pool().Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schemaName)); err != nil {
		adminDB.Close()
		t.Fatalf("create schema: %v", err)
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

	clk := &fakeClock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)}
	repo := NewRepository(scopedDB, clk)
	chatID := int64(-100999888)

	created, first, err := repo.Enqueue(ctx, EnqueueInput{
		EventType:       EventReportDispatched,
		Channel:         ChannelTelegram,
		RecipientChatID: &chatID,
		Payload:         map[string]any{"ticket_code": "ILP-000010"},
		DedupeKey:       "pg-dedupe-1",
		MaxAttempts:     2,
	})
	if err != nil || !created {
		t.Fatalf("Enqueue first: created=%v err=%v", created, err)
	}
	createdDup, dup, err := repo.Enqueue(ctx, EnqueueInput{
		EventType:       EventReportDispatched,
		Channel:         ChannelTelegram,
		RecipientChatID: &chatID,
		Payload:         map[string]any{"ticket_code": "ILP-000010"},
		DedupeKey:       "pg-dedupe-1",
		MaxAttempts:     2,
	})
	if err != nil || createdDup || dup.ID != first.ID {
		t.Fatalf("Enqueue duplicate: created=%v id=%s want=%s err=%v", createdDup, dup.ID, first.ID, err)
	}

	claimed, err := repo.ClaimNext(ctx, ChannelTelegram, "worker-a", 30*time.Second)
	if err != nil || claimed.ID != first.ID || claimed.Status != StatusSending || claimed.Attempts != 1 {
		t.Fatalf("ClaimNext: %+v err=%v", claimed, err)
	}
	// Second worker sees no available row while leased
	if _, err := repo.ClaimNext(ctx, ChannelTelegram, "worker-b", 30*time.Second); !errors.Is(err, ErrNoNotificationAvailable) {
		t.Fatalf("expected ErrNoNotificationAvailable, got %v", err)
	}
	// Wrong worker fencing rejected
	if err := repo.MarkSent(ctx, claimed.ID, "worker-b", nil); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost for wrong worker, got %v", err)
	}

	// Lease expires -> ReapStuck requeues for retry
	clk.Advance(45 * time.Second)
	reaped, err := repo.ReapStuck(ctx, 10, 5*time.Second, 30*time.Second)
	if err != nil || reaped != 1 {
		t.Fatalf("ReapStuck: reaped=%d err=%v", reaped, err)
	}
	clk.Advance(10 * time.Second)
	claimed2, err := repo.ClaimNext(ctx, ChannelTelegram, "worker-b", 30*time.Second)
	if err != nil || claimed2.Attempts != 2 {
		t.Fatalf("ClaimNext after reap: %+v err=%v", claimed2, err)
	}
	msgID := int64(445566)
	if err := repo.MarkSent(ctx, claimed2.ID, "worker-b", &msgID); err != nil {
		t.Fatalf("MarkSent: %v", err)
	}
}
