package sla

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/technician"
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

func TestFormattersPIIFreeAndNoEmDash(t *testing.T) {
	now := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	cat := report.CategoryClassroom
	prio := 5
	sum := "AC kelas mengeluarkan percikan listrik"
	loc := "Gedung TULT Ruang 0304"
	tech := "Budi Teknisi"

	c := breachCandidate{
		ID:               "11111111-1111-4111-8111-111111111111",
		TicketNumber:     42,
		Status:           report.StatusInProgress,
		LocationCategory: &cat,
		PriorityScore:    &prio,
		DamageSummary:    &sum,
		Description:      sum,
		LocationNote:     &loc,
		ReviewDueAt:      &now,
		ResponseDueAt:    &now,
		ResolutionDueAt:  &now,
		AssigneeName:     &tech,
	}

	messages := []string{
		FormatManualReviewBreachMessage(c),
		FormatP5ResponseBreachMessage(c, false),
		FormatP5ResponseBreachMessage(c, true),
		FormatStandardResponseBreachAdminMessage(c),
		FormatStandardResponseBreachGroupReminder(c),
		FormatResolutionBreachAdminMessage(c),
		FormatResolutionBreachTechnicianDM(c),
	}

	for i, msg := range messages {
		if !strings.Contains(msg, "ILP-000042") {
			t.Errorf("message[%d] missing ticket code: %s", i, msg)
		}
		if strings.Contains(msg, "\u2014") {
			t.Errorf("message[%d] contains forbidden em dash: %s", i, msg)
		}
		if strings.Contains(strings.ToLower(msg), "@campus.local") || strings.Contains(strings.ToLower(msg), "pelapor:") {
			t.Errorf("message[%d] leaked reporter PII: %s", i, msg)
		}
	}
}

func TestWarnThrottlingCooldown(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)}
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	s := NewScanner(nil, clk, logger, Config{WarnCooldown: 5 * time.Minute})

	s.warnMissingGroup(context.Background(), "k1", "first warn")
	s.warnMissingGroup(context.Background(), "k1", "suppressed warn")
	if got := strings.Count(buf.String(), "first warn") + strings.Count(buf.String(), "suppressed warn"); got != 1 {
		t.Fatalf("expected 1 throttled warning within cooldown, got %d (log=%s)", got, buf.String())
	}

	clk.Advance(6 * time.Minute)
	s.warnMissingGroup(context.Background(), "k1", "after cooldown")
	if !strings.Contains(buf.String(), "after cooldown") {
		t.Fatalf("expected warning after cooldown elapsed, log=%s", buf.String())
	}

	s.clearWarn("k1")
	s.warnMissingGroup(context.Background(), "k1", "after clear")
	if !strings.Contains(buf.String(), "after clear") {
		t.Fatalf("expected warning immediately after clearWarn, log=%s", buf.String())
	}
}

type fakeSummaryReader struct {
	gotFrom *time.Time
	gotTo   *time.Time
	out     Summary
	err     error
}

func (f *fakeSummaryReader) Summary(_ context.Context, from, to *time.Time) (Summary, error) {
	f.gotFrom = from
	f.gotTo = to
	return f.out, f.err
}

func TestSummaryHandlerAuthAndValidation(t *testing.T) {
	reader := &fakeSummaryReader{
		out: Summary{
			TotalReports:          10,
			ActiveBreachedReports: 2,
			ResponseMet:           7,
			ResponseBreached:      1,
		},
	}
	h := NewHandler(reader, nil, nil)

	// Unauthenticated request via RegisterRoutes -> 401
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/sla/summary", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthRec.Code)
	}

	// Invalid date -> 400
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/sla/summary?from=not-a-date", nil)
	badRec := httptest.NewRecorder()
	h.handleSummary(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid from status = %d, want 400", badRec.Code)
	}

	// from > to -> 400
	rangeReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/sla/summary?from=2026-12-15&to=2026-12-10", nil)
	rangeRec := httptest.NewRecorder()
	h.handleSummary(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusBadRequest {
		t.Fatalf("inverted date range status = %d, want 400", rangeRec.Code)
	}

	// Valid request -> 200
	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/sla/summary?from=2026-12-01&to=2026-12-12", nil)
	okReq = okReq.WithContext(auth.ContextWithUser(okReq.Context(), auth.User{ID: "admin-1", Role: auth.RoleAdmin}))
	okRec := httptest.NewRecorder()
	h.handleSummary(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid summary status = %d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}
	if reader.gotFrom == nil || reader.gotTo == nil {
		t.Fatalf("expected parsed from/to timestamps, got from=%v to=%v", reader.gotFrom, reader.gotTo)
	}
	var resp struct {
		Data Summary `json:"data"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Data.TotalReports != 10 || resp.Data.ActiveBreachedReports != 2 {
		t.Fatalf("unexpected summary payload: %+v", resp.Data)
	}
}

func setupTestSchema(t *testing.T) (*database.DB, func()) {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL SLA integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL SLA test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL SLA test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_sla_" + hex.EncodeToString(rnd[:])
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
	migrator, err := database.NewMigratorFromFS(scopedDB.Pool(), migrations.Files)
	if err != nil {
		scopedDB.Close()
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
		t.Fatalf("NewMigratorFromFS: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		scopedDB.Close()
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
		t.Fatalf("migrator.Up: %v", err)
	}

	cleanup := func() {
		scopedDB.Close()
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
	}
	return scopedDB, cleanup
}

func TestSLAScannerPostgresIntegration(t *testing.T) {
	scopedDB, cleanup := setupTestSchema(t)
	defer cleanup()

	ctx := context.Background()
	baseTime := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	clk := &fakeClock{t: baseTime}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	scanner := NewScanner(scopedDB, clk, logger, Config{ScanInterval: 30 * time.Second, WarnCooldown: 5 * time.Minute})

	// Seed reporter + active technician with private chat ID
	var reporterID, techID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name, role)
		VALUES ('rep-sla@campus.local', 'hash', 'Reporter Rahasia', 'REPORTER')
		RETURNING id
	`).Scan(&reporterID); err != nil {
		t.Fatalf("insert reporter: %v", err)
	}
	techChatID := int64(777888999)
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO technicians (full_name, specialization, telegram_user_id, telegram_private_chat_id, onboarding_status)
		VALUES ('Teknisi Kelas', 'CLASSROOM', 777888999, $1, 'ACTIVE')
		RETURNING id
	`, techChatID).Scan(&techID); err != nil {
		t.Fatalf("insert technician: %v", err)
	}

	// 1) Breached NEEDS_REVIEW report (Rule 1)
	var reviewRepID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			created_at, needs_review_at, review_due_at
		) VALUES ($1, 'Lampu koridor redup sekali dan berkedip', 'Gedung A Lt 2', 'NEEDS_REVIEW', 'FAILED',
		          $2, $2, $3)
		RETURNING id
	`, reporterID, baseTime.Add(-30*time.Minute), baseTime.Add(-15*time.Minute)).Scan(&reviewRepID); err != nil {
		t.Fatalf("insert review report: %v", err)
	}

	// 2) Breached P5 DISPATCHED report (Rule 2 - fallback to ADMIN_ALERT first)
	var p5FallbackRepID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			location_category, category_source, priority_score, priority_source, damage_summary,
			created_at, dispatched_at, response_due_at, resolution_due_at
		) VALUES ($1, 'Panel listrik berasap di ruang kelas', 'Gedung TULT 0401', 'DISPATCHED', 'COMPLETED',
		          'CLASSROOM', 'AI', 5, 'AI', 'Panel listrik berasap',
		          $2, $2, $3, $4)
		RETURNING id
	`, reporterID, baseTime.Add(-30*time.Minute), baseTime.Add(-15*time.Minute), baseTime.Add(23*time.Hour)).Scan(&p5FallbackRepID); err != nil {
		t.Fatalf("insert P5 report: %v", err)
	}

	// 3) Breached P3 DISPATCHED report (Rule 3 - requires BOTH ADMIN_ALERT and TECHNICIAN_GROUP)
	var p3RepID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			location_category, category_source, priority_score, priority_source, damage_summary,
			created_at, dispatched_at, response_due_at, resolution_due_at
		) VALUES ($1, 'Proyektor ruang kelas mati total', 'Gedung B 201', 'DISPATCHED', 'COMPLETED',
		          'CLASSROOM', 'AI', 3, 'AI', 'Proyektor tidak menyala',
		          $2, $2, $3, $4)
		RETURNING id
	`, reporterID, baseTime.Add(-5*time.Hour), baseTime.Add(-1*time.Hour), baseTime.Add(67*time.Hour)).Scan(&p3RepID); err != nil {
		t.Fatalf("insert P3 report: %v", err)
	}

	// 4a) Breached DISPATCHED Resolution report (Rule 4 - ADMIN_ALERT only, no tech DM)
	var resDispatchedID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			location_category, category_source, priority_score, priority_source, damage_summary,
			created_at, dispatched_at, response_due_at, response_escalated_at, resolution_due_at
		) VALUES ($1, 'Pipa bocor di lapangan parkir', 'Parkir Utara', 'DISPATCHED', 'COMPLETED',
		          'PUBLIC_INFRASTRUCTURE', 'AI', 4, 'AI', 'Pipa air pecah',
		          $2, $2, $3, $3, $4)
		RETURNING id
	`, reporterID, baseTime.Add(-50*time.Hour), baseTime.Add(-49*time.Hour), baseTime.Add(-2*time.Hour)).Scan(&resDispatchedID); err != nil {
		t.Fatalf("insert DISPATCHED resolution report: %v", err)
	}

	// 4b) Breached IN_PROGRESS Resolution report (Rule 4 - ADMIN_ALERT + tech DM)
	var resInProgressID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			location_category, category_source, priority_score, priority_source, damage_summary,
			assigned_technician_id, created_at, dispatched_at, assigned_at, started_at,
			response_due_at, resolution_due_at
		) VALUES ($1, 'AC ruang lab tidak dingin sama sekali', 'Lab Komputer 3', 'IN_PROGRESS', 'COMPLETED',
		          'CLASSROOM', 'AI', 4, 'AI', 'AC ruang lab rusak',
		          $2, $3, $3, $4, $4, $5, $6)
		RETURNING id
	`, reporterID, techID, baseTime.Add(-50*time.Hour), baseTime.Add(-49*time.Hour-30*time.Minute), baseTime.Add(-49*time.Hour), baseTime.Add(-2*time.Hour)).Scan(&resInProgressID); err != nil {
		t.Fatalf("insert IN_PROGRESS resolution report: %v", err)
	}

	// 5) Non-eligible COMPLETED report (even with past deadlines) -> must NEVER be escalated
	var completedRepID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			location_category, category_source, priority_score, priority_source, damage_summary,
			assigned_technician_id, created_at, dispatched_at, assigned_at, started_at, completed_at,
			response_due_at, resolution_due_at
		) VALUES ($1, 'Kran toilet bocor sudah diperbaiki', 'Toilet Lt 1', 'COMPLETED', 'COMPLETED',
		          'PUBLIC_INFRASTRUCTURE', 'AI', 3, 'AI', 'Kran toilet bocor',
		          $2, $3, $3, $4, $4, $5, $6, $7)
		RETURNING id
	`, reporterID, techID, baseTime.Add(-80*time.Hour), baseTime.Add(-79*time.Hour), baseTime.Add(-70*time.Hour), baseTime.Add(-76*time.Hour), baseTime.Add(-8*time.Hour)).Scan(&completedRepID); err != nil {
		t.Fatalf("insert COMPLETED report: %v", err)
	}

	// PASS 1: NO Telegram groups configured -> 0 escalations, *_escalated_at remain NULL, warnings emitted
	stats1, err := scanner.ScanOnce(ctx)
	if err != nil {
		t.Fatalf("ScanOnce without groups: %v", err)
	}
	if stats1.TotalEscalated() != 0 || stats1.SkippedMissingGroup < 4 {
		t.Fatalf("without groups: expected 0 escalated & >=4 skipped, got %+v", stats1)
	}
	var stampedCount int
	if err := scopedDB.Pool().QueryRow(ctx, `
		SELECT count(*) FROM reports
		 WHERE review_escalated_at IS NOT NULL
		    OR response_escalated_at IS NOT NULL AND id <> $1
		    OR resolution_escalated_at IS NOT NULL
	`, resDispatchedID).Scan(&stampedCount); err != nil {
		t.Fatalf("check unstamped: %v", err)
	}
	if stampedCount != 0 {
		t.Fatalf("expected 0 stamped reports when groups missing, got %d", stampedCount)
	}

	// Register ONLY ADMIN_ALERT group (no ESCALATION, no TECHNICIAN_GROUP yet)
	adminChatID := int64(-100700001)
	if _, err := scopedDB.Pool().Exec(ctx, `
		INSERT INTO telegram_groups (chat_id, title, purpose, is_active)
		VALUES ($1, 'Admin Alert Group', $2, true)
	`, adminChatID, technician.GroupPurposeAdminAlert); err != nil {
		t.Fatalf("insert ADMIN_ALERT group: %v", err)
	}

	// PASS 2: Rule 1 (Review), Rule 2 (P5 fallback to ADMIN_ALERT), Rule 4 (Resolution x2) escalate;
	// Rule 3 (P3) MUST still defer because CLASSROOM TECHNICIAN_GROUP is missing!
	stats2, err := scanner.ScanOnce(ctx)
	if err != nil {
		t.Fatalf("ScanOnce with ADMIN_ALERT only: %v", err)
	}
	if stats2.ReviewEscalated != 1 || stats2.P5ResponseEscalated != 1 || stats2.ResponseEscalated != 0 || stats2.ResolutionEscalated != 2 {
		t.Fatalf("Pass 2 stats mismatch: %+v", stats2)
	}

	// Verify P3 is still unstamped and has 0 outbox rows
	var p3Escalated *time.Time
	if err := scopedDB.Pool().QueryRow(ctx, `SELECT response_escalated_at FROM reports WHERE id = $1`, p3RepID).Scan(&p3Escalated); err != nil {
		t.Fatalf("check P3 escalated: %v", err)
	}
	if p3Escalated != nil {
		t.Fatalf("P3 must NOT be stamped while CLASSROOM technician group is missing")
	}

	// Verify P5 fell back to ADMIN_ALERT chat ID and kept status = DISPATCHED
	var p5ChatID int64
	var p5EventType string
	var p5Payload []byte
	if err := scopedDB.Pool().QueryRow(ctx, `
		SELECT recipient_chat_id, event_type, payload FROM notifications WHERE dedupe_key = $1
	`, "sla:response:"+p5FallbackRepID+":escalation").Scan(&p5ChatID, &p5EventType, &p5Payload); err != nil {
		t.Fatalf("fetch P5 fallback notification: %v", err)
	}
	if p5ChatID != adminChatID || p5EventType != notification.EventSLAResponseBreach || !strings.Contains(string(p5Payload), "ADMIN_ALERT") {
		t.Fatalf("expected P5 fallback to ADMIN_ALERT (%d) event=%s, got chat=%d event=%s payload=%s", adminChatID, notification.EventSLAResponseBreach, p5ChatID, p5EventType, string(p5Payload))
	}

	// Verify timeline audit wording uses queued wording (Keputusan 4) and never claims sent
	var historyNote string
	if err := scopedDB.Pool().QueryRow(ctx, `
		SELECT note FROM report_status_history WHERE report_id = $1 AND actor_type = 'SYSTEM'
	`, p5FallbackRepID).Scan(&historyNote); err != nil {
		t.Fatalf("fetch P5 history note: %v", err)
	}
	if !strings.Contains(historyNote, "dimasukkan ke antrean notifikasi") {
		t.Fatalf("unexpected P5 history note: %q", historyNote)
	}

	// Verify Rule 4 DISPATCHED queued 1 notification (ADMIN_ALERT only) vs IN_PROGRESS queued 2 (ADMIN_ALERT + tech DM)
	var dispNotifCount, inProgNotifCount int
	_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM notifications WHERE report_id = $1`, resDispatchedID).Scan(&dispNotifCount)
	_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM notifications WHERE report_id = $1`, resInProgressID).Scan(&inProgNotifCount)
	if dispNotifCount != 1 || inProgNotifCount != 2 {
		t.Fatalf("resolution outbox counts: dispatched=%d (want 1), in_progress=%d (want 2)", dispNotifCount, inProgNotifCount)
	}

	// Now register TECHNICIAN_GROUP (CLASSROOM) AND ESCALATION group + insert a 2nd P5 report
	techGroupChatID := int64(-100700002)
	escChatID := int64(-100700003)
	if _, err := scopedDB.Pool().Exec(ctx, `
		INSERT INTO telegram_groups (chat_id, title, purpose, specialization, is_active)
		VALUES ($1, 'Grup Teknisi Kelas', 'TECHNICIAN_GROUP', 'CLASSROOM', true),
		       ($2, 'Grup Eskalasi Sarpras', 'ESCALATION', NULL, true)
	`, techGroupChatID, escChatID); err != nil {
		t.Fatalf("insert TECHNICIAN_GROUP and ESCALATION: %v", err)
	}

	var p5EscRepID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			location_category, category_source, priority_score, priority_source, damage_summary,
			created_at, dispatched_at, response_due_at, resolution_due_at
		) VALUES ($1, 'Kebocoran kabel utama ruang kelas', 'Gedung C 101', 'DISPATCHED', 'COMPLETED',
		          'CLASSROOM', 'AI', 5, 'AI', 'Kabel utama terbakar',
		          $2, $2, $3, $4)
		RETURNING id
	`, reporterID, baseTime.Add(-20*time.Minute), baseTime.Add(-5*time.Minute), baseTime.Add(23*time.Hour)).Scan(&p5EscRepID); err != nil {
		t.Fatalf("insert second P5 report: %v", err)
	}

	// PASS 3: P3 escalates to BOTH ADMIN_ALERT and TECHNICIAN_GROUP; 2nd P5 escalates to ESCALATION group!
	stats3, err := scanner.ScanOnce(ctx)
	if err != nil {
		t.Fatalf("ScanOnce with all groups: %v", err)
	}
	if stats3.ReviewEscalated != 0 || stats3.P5ResponseEscalated != 1 || stats3.ResponseEscalated != 1 || stats3.ResolutionEscalated != 0 {
		t.Fatalf("Pass 3 stats mismatch: %+v", stats3)
	}

	var p5EscTargetChat int64
	if err := scopedDB.Pool().QueryRow(ctx, `
		SELECT recipient_chat_id FROM notifications WHERE dedupe_key = $1
	`, "sla:response:"+p5EscRepID+":escalation").Scan(&p5EscTargetChat); err != nil {
		t.Fatalf("fetch ESCALATION target notification: %v", err)
	}
	if p5EscTargetChat != escChatID {
		t.Fatalf("expected P5 to route to ESCALATION (%d), got %d", escChatID, p5EscTargetChat)
	}

	var p3NotifCount int
	_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM notifications WHERE report_id = $1`, p3RepID).Scan(&p3NotifCount)
	if p3NotifCount != 2 {
		t.Fatalf("expected 2 outbox notifications for P3 response breach (admin + group), got %d", p3NotifCount)
	}

	// Verify COMPLETED report was never touched
	var completedNotifs int
	_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM notifications WHERE report_id = $1`, completedRepID).Scan(&completedNotifs)
	if completedNotifs != 0 {
		t.Fatalf("COMPLETED report must never be escalated, got %d notifications", completedNotifs)
	}

	// PASS 4 (Idempotency): zero new escalations
	stats4, err := scanner.ScanOnce(ctx)
	if err != nil {
		t.Fatalf("ScanOnce idempotency pass: %v", err)
	}
	if stats4.TotalEscalated() != 0 {
		t.Fatalf("expected 0 escalations on repeat pass, got %+v", stats4)
	}

	// Verify Summary endpoint query math
	sum, err := scanner.Summary(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.TotalReports != 7 || sum.NeedsReviewReports != 1 || sum.ReviewBreached != 1 || sum.CompletedReports != 1 {
		t.Fatalf("unexpected Summary totals: %+v", sum)
	}
	if len(sum.ByPriority) != 5 || sum.ByPriority[0].PriorityScore != 5 || sum.ByPriority[4].PriorityScore != 1 {
		t.Fatalf("expected ByPriority ordered 5..1, got %+v", sum.ByPriority)
	}
	if sum.ByPriority[0].TotalReports != 2 || sum.ByPriority[0].ResponseBreached != 2 {
		t.Fatalf("expected P5 total=2 response_breached=2, got %+v", sum.ByPriority[0])
	}
}

func TestSLAScannerConcurrencyAndRestartRecovery(t *testing.T) {
	scopedDB, cleanup := setupTestSchema(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := &fakeClock{t: now}

	var reporterID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name, role)
		VALUES ('conc@campus.local', 'hash', 'Reporter Conc', 'REPORTER')
		RETURNING id
	`).Scan(&reporterID); err != nil {
		t.Fatalf("insert reporter: %v", err)
	}
	if _, err := scopedDB.Pool().Exec(ctx, `
		INSERT INTO telegram_groups (chat_id, title, purpose, is_active)
		VALUES (-100800001, 'Admin Alert', 'ADMIN_ALERT', true)
	`); err != nil {
		t.Fatalf("insert ADMIN_ALERT: %v", err)
	}

	// Insert 3 breached NEEDS_REVIEW reports for concurrency race test
	for i := 0; i < 3; i++ {
		if _, err := scopedDB.Pool().Exec(ctx, `
			INSERT INTO reports (
				reporter_id, description, location_note, status, ai_status,
				created_at, needs_review_at, review_due_at
			) VALUES ($1, 'Kerusakan fasilitas perlu tinjauan admin', 'Gedung D', 'NEEDS_REVIEW', 'FAILED',
			          $2, $2, $3)
		`, reporterID, now.Add(-30*time.Minute), now.Add(-15*time.Minute)); err != nil {
			t.Fatalf("insert concurrency report %d: %v", i, err)
		}
	}

	// Run 5 scanners concurrently
	var wg sync.WaitGroup
	var totalMu sync.Mutex
	totalEsc := 0
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc := NewScanner(scopedDB, clk, nil, Config{})
			st, err := sc.ScanOnce(ctx)
			if err != nil {
				t.Errorf("concurrent ScanOnce error: %v", err)
				return
			}
			totalMu.Lock()
			totalEsc += st.TotalEscalated()
			totalMu.Unlock()
		}()
	}
	wg.Wait()

	if totalEsc != 3 {
		t.Fatalf("expected exactly 3 total escalations across 5 concurrent scanners, got %d", totalEsc)
	}
	var notifCount, histCount int
	_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM notifications`).Scan(&notifCount)
	_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM report_status_history WHERE actor_type = 'SYSTEM'`).Scan(&histCount)
	if notifCount != 3 || histCount != 3 {
		t.Fatalf("expected 3 notifications & 3 history rows, got notifs=%d hist=%d", notifCount, histCount)
	}

	// Worker restart/recovery test: insert a new breached report while no loop is running,
	// then start a fresh Scanner via RunLoop and verify it escalates on immediate startup pass.
	var restartRepID string
	if err := scopedDB.Pool().QueryRow(ctx, `
		INSERT INTO reports (
			reporter_id, description, location_note, status, ai_status,
			created_at, needs_review_at, review_due_at
		) VALUES ($1, 'Laporan terlewat saat worker sempat mati', 'Gedung E', 'NEEDS_REVIEW', 'FAILED',
		          $2, $2, $3)
		RETURNING id
	`, reporterID, now.Add(-40*time.Minute), now.Add(-20*time.Minute)).Scan(&restartRepID); err != nil {
		t.Fatalf("insert restart report: %v", err)
	}

	loopCtx, cancel := context.WithCancel(ctx)
	freshScanner := NewScanner(scopedDB, clk, nil, Config{ScanInterval: 10 * time.Second})
	done := make(chan struct{})
	go func() {
		defer close(done)
		freshScanner.RunLoop(loopCtx)
	}()

	deadline := time.Now().Add(3 * time.Second)
	escalated := false
	for time.Now().Before(deadline) {
		var escAt *time.Time
		_ = scopedDB.Pool().QueryRow(ctx, `SELECT review_escalated_at FROM reports WHERE id = $1`, restartRepID).Scan(&escAt)
		if escAt != nil {
			escalated = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	<-done

	if !escalated {
		t.Fatalf("expected fresh Scanner RunLoop to escalate pre-existing breach immediately on restart")
	}
}
