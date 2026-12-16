package notification

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"ilapor/backend/internal/auth"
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
	var payloadBytes []byte
	switch p := in.Payload.(type) {
	case []byte:
		payloadBytes = p
	case json.RawMessage:
		payloadBytes = p
	default:
		b, _ := json.Marshal(in.Payload)
		payloadBytes = b
	}
	maxAtt := in.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 5
	}
	nextAt := in.NextAttemptAt
	if nextAt.IsZero() {
		nextAt = m.clk.Now()
	}
	status := StatusPending
	var sentAt *time.Time
	if in.Channel == ChannelInApp {
		status = StatusSent
		now := m.clk.Now()
		sentAt = &now
	}
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", len(m.items)+1)
	n := Notification{
		ID:              id,
		ReportID:        in.ReportID,
		EventType:       in.EventType,
		Channel:         in.Channel,
		RecipientChatID: in.RecipientChatID,
		RecipientUserID: in.RecipientUserID,
		Payload:         payloadBytes,
		DedupeKey:       in.DedupeKey,
		Status:          status,
		MaxAttempts:     maxAtt,
		NextAttemptAt:   nextAt,
		SentAt:          sentAt,
		CreatedAt:       m.clk.Now(),
	}
	m.items[n.ID] = n
	m.byDedupe[n.DedupeKey] = n.ID
	return true, n, nil
}

func (m *memOutboxStore) EnqueueInApp(ctx context.Context, in EnqueueInput) (bool, Notification, error) {
	if in.RecipientUserID == nil || strings.TrimSpace(*in.RecipientUserID) == "" {
		return false, Notification{}, errors.New("recipient_user_id is required")
	}
	in.Channel = ChannelInApp
	return m.Enqueue(ctx, in)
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

func (m *memOutboxStore) ListInAppByUser(_ context.Context, userID string, unreadOnly bool, page, pageSize int) ([]Notification, int, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Notification
	unread := 0
	for _, n := range m.items {
		if n.Channel != ChannelInApp || n.RecipientUserID == nil || *n.RecipientUserID != userID {
			continue
		}
		if n.ReadAt == nil {
			unread++
		}
		if unreadOnly && n.ReadAt != nil {
			continue
		}
		all = append(all, n)
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	total := len(all)
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	start := (page - 1) * pageSize
	if start >= total {
		return []Notification{}, total, unread, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return all[start:end], total, unread, nil
}

func (m *memOutboxStore) MarkInAppRead(_ context.Context, id, userID string) (Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.items[id]
	if !ok || n.Channel != ChannelInApp || n.RecipientUserID == nil || *n.RecipientUserID != userID {
		return Notification{}, ErrNotificationNotFound
	}
	if n.ReadAt == nil {
		now := m.clk.Now()
		n.ReadAt = &now
		m.items[id] = n
	}
	return n, nil
}

func TestInAppHandlerUserIsolation(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)}
	store := newMemOutboxStore(clk)
	userA := "11111111-1111-4111-8111-111111111111"
	userB := "22222222-2222-4222-8222-222222222222"
	repID := "33333333-3333-4333-8333-333333333333"

	_, notifA, err := store.EnqueueInApp(context.Background(), EnqueueInput{
		ReportID:        &repID,
		EventType:       EventReportCreated,
		RecipientUserID: &userA,
		Payload: InAppPayload{
			TicketCode:   "ILP-000101",
			Title:        "Laporan diterima",
			Message:      "Laporan Anda sedang dianalisis.",
			ReportStatus: "SUBMITTED",
		},
		DedupeKey: "inapp:rep-a:created",
	})
	if err != nil {
		t.Fatalf("EnqueueInApp userA: %v", err)
	}
	clk.Advance(time.Second)
	_, notifB, err := store.EnqueueInApp(context.Background(), EnqueueInput{
		ReportID:        &repID,
		EventType:       EventReportCompleted,
		RecipientUserID: &userB,
		Payload: InAppPayload{
			TicketCode:   "ILP-000102",
			Title:        "Laporan selesai",
			Message:      "Perbaikan selesai.",
			ReportStatus: "COMPLETED",
		},
		DedupeKey: "inapp:rep-b:completed",
	})
	if err != nil {
		t.Fatalf("EnqueueInApp userB: %v", err)
	}

	h := NewHandler(store, nil, nil)

	// Unauthenticated request via RegisterRoutes must return 401
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/notifications", nil)
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/v1/notifications status = %d, want 401", unauthRec.Code)
	}

	// User A sees ONLY User A's notification
	reqA := httptest.NewRequest(http.MethodGet, "/api/v1/notifications", nil)
	reqA = reqA.WithContext(auth.ContextWithUser(reqA.Context(), auth.User{ID: userA, Role: auth.RoleReporter}))
	recA := httptest.NewRecorder()
	h.handleList(recA, reqA)
	if recA.Code != http.StatusOK {
		t.Fatalf("userA list status = %d, want 200", recA.Code)
	}
	var listResp struct {
		Data []InAppItem `json:"data"`
		Meta struct {
			Total       int `json:"total"`
			UnreadCount int `json:"unread_count"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(recA.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode userA list: %v", err)
	}
	if len(listResp.Data) != 1 || listResp.Data[0].ID != notifA.ID || listResp.Meta.UnreadCount != 1 {
		t.Fatalf("userA must only see own notification %s, got %+v", notifA.ID, listResp)
	}

	// User B cannot mark User A's notification read -> 404 NOT_FOUND
	crossReq := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+notifA.ID+"/read", nil)
	crossReq.SetPathValue("id", notifA.ID)
	crossReq = crossReq.WithContext(auth.ContextWithUser(crossReq.Context(), auth.User{ID: userB, Role: auth.RoleReporter}))
	crossRec := httptest.NewRecorder()
	h.handleMarkRead(crossRec, crossReq)
	if crossRec.Code != http.StatusNotFound {
		t.Fatalf("cross-user mark read status = %d, want 404", crossRec.Code)
	}
	if store.items[notifA.ID].ReadAt != nil {
		t.Fatalf("userA notification was mutated by userB")
	}

	// User A marks own notification read -> 200 and unread_count drops to 0
	ownReq := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+notifA.ID+"/read", nil)
	ownReq.SetPathValue("id", notifA.ID)
	ownReq = ownReq.WithContext(auth.ContextWithUser(ownReq.Context(), auth.User{ID: userA, Role: auth.RoleReporter}))
	ownRec := httptest.NewRecorder()
	h.handleMarkRead(ownRec, ownReq)
	if ownRec.Code != http.StatusOK {
		t.Fatalf("own mark read status = %d, want 200 (body=%s)", ownRec.Code, ownRec.Body.String())
	}
	if store.items[notifA.ID].ReadAt == nil {
		t.Fatalf("expected userA notification ReadAt to be set")
	}
	if store.items[notifB.ID].ReadAt != nil {
		t.Fatalf("userB notification should remain unread")
	}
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

	// Verify PostgreSQL IN_APP notification user isolation
	var userA, userB string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name, role)
		VALUES ('notif-a@campus.local', 'hash', 'Reporter A', 'REPORTER')
		RETURNING id
	`).Scan(&userA); err != nil {
		t.Fatalf("insert userA: %v", err)
	}
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name, role)
		VALUES ('notif-b@campus.local', 'hash', 'Reporter B', 'REPORTER')
		RETURNING id
	`).Scan(&userB); err != nil {
		t.Fatalf("insert userB: %v", err)
	}

	createdA, inAppA, err := repo.EnqueueInApp(ctx, EnqueueInput{
		EventType:       EventReportCreated,
		RecipientUserID: &userA,
		Payload:         InAppPayload{TicketCode: "ILP-000020", Title: "Laporan Diterima", Message: "Sedang dianalisis AI."},
		DedupeKey:       "pg-inapp-a-1",
	})
	if err != nil || !createdA || inAppA.Status != StatusSent {
		t.Fatalf("EnqueueInApp A: created=%v status=%s err=%v", createdA, inAppA.Status, err)
	}

	// User B must see 0 notifications and fail to mark User A's notification read
	itemsB, totalB, unreadB, err := repo.ListInAppByUser(ctx, userB, false, 1, 20)
	if err != nil || len(itemsB) != 0 || totalB != 0 || unreadB != 0 {
		t.Fatalf("userB should see 0 notifications, got len=%d total=%d unread=%d err=%v", len(itemsB), totalB, unreadB, err)
	}
	if _, err := repo.MarkInAppRead(ctx, inAppA.ID, userB); !errors.Is(err, ErrNotificationNotFound) {
		t.Fatalf("cross-user MarkInAppRead = %v, want ErrNotificationNotFound", err)
	}

	// User A sees 1 unread notification, marks read, unread becomes 0
	itemsA, totalA, unreadA, err := repo.ListInAppByUser(ctx, userA, false, 1, 20)
	if err != nil || len(itemsA) != 1 || totalA != 1 || unreadA != 1 {
		t.Fatalf("userA list before read: len=%d total=%d unread=%d err=%v", len(itemsA), totalA, unreadA, err)
	}
	readA, err := repo.MarkInAppRead(ctx, inAppA.ID, userA)
	if err != nil || readA.ReadAt == nil {
		t.Fatalf("userA MarkInAppRead: readAt=%v err=%v", readA.ReadAt, err)
	}
	_, _, unreadAfter, err := repo.ListInAppByUser(ctx, userA, true, 1, 20)
	if err != nil || unreadAfter != 0 {
		t.Fatalf("userA unread after read: unread=%d err=%v", unreadAfter, err)
	}
}
