package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/dispatch"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/storage"
	"ilapor/backend/internal/technician"
	"ilapor/backend/migrations"
)

// minimalValidJPEG returns a valid minimal JPEG binary passing magic-byte validation.
func minimalValidJPEG() []byte {
	return []byte{
		0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0x00, 0x01,
		0x01, 0x01, 0x00, 0x48, 0x00, 0x48, 0x00, 0x00, 0xFF, 0xDB, 0x00, 0x43,
		0x00, 0x08, 0x06, 0x06, 0x07, 0x06, 0x05, 0x08, 0x07, 0x07, 0x07, 0x09,
		0x09, 0x08, 0x0A, 0x0C, 0x14, 0x0D, 0x0C, 0x0B, 0x0B, 0x0C, 0x19, 0x12,
		0x13, 0x0F, 0x14, 0x1D, 0x1A, 0x1F, 0x1E, 0x1D, 0x1A, 0x1C, 0x1C, 0x20,
		0x24, 0x2E, 0x27, 0x20, 0x22, 0x2C, 0x23, 0x1C, 0x1C, 0x28, 0x37, 0x29,
		0x2C, 0x30, 0x31, 0x34, 0x34, 0x34, 0x1F, 0x27, 0x39, 0x3D, 0x38, 0x32,
		0x3C, 0x2E, 0x33, 0x34, 0x32, 0xFF, 0xD9,
	}
}

func TestClientTokenRedactionAndRetryAfter(t *testing.T) {
	const secretToken = "987654321:AAFakeSecretTokenValueForUnitTestOnly"

	// 1. Network error on closed server must NEVER leak secretToken
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	client := NewClient(secretToken, WithBaseURL(closedURL))
	_, err := client.SendMessage(context.Background(), SendMessageRequest{ChatID: -1001, Text: "test"})
	if err == nil {
		t.Fatal("expected network error on closed server")
	}
	if strings.Contains(err.Error(), secretToken) || strings.Contains(err.Error(), "AAFakeSecretTokenValue") {
		t.Fatalf("client error leaked bot token: %s", err.Error())
	}

	// 2. 429 Too Many Requests parses retry_after and marks error non-permanent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":17}}`))
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"status":"administrator"}}`))
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_id":"f1","file_size":90,"file_path":"photos/p1.jpg"}}`))
		case strings.HasSuffix(r.URL.Path, "/photos/p1.jpg"):
			_, _ = w.Write(minimalValidJPEG())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c2 := NewClient(secretToken, WithBaseURL(srv.URL))
	_, err = c2.SendMessage(context.Background(), SendMessageRequest{ChatID: -1001, Text: "hi"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Permanent || apiErr.RetryAfter != 17*time.Second {
		t.Fatalf("expected non-permanent 429 with RetryAfter=17s, got %#v (err=%v)", apiErr, err)
	}

	member, err := c2.GetChatMember(context.Background(), -1001, 55)
	if err != nil || member.Status != "administrator" {
		t.Fatalf("GetChatMember = %+v, %v", member, err)
	}

	fi, err := c2.GetFile(context.Background(), "f1")
	if err != nil || fi.FilePath != "photos/p1.jpg" {
		t.Fatalf("GetFile = %+v, %v", fi, err)
	}
	rc, err := c2.DownloadFile(context.Background(), fi.FilePath, 1024*1024)
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	defer rc.Close()
	data, _ := io.ReadAll(rc)
	if !bytes.Equal(data, minimalValidJPEG()) {
		t.Fatalf("downloaded bytes mismatch: got %d bytes", len(data))
	}
}

func TestFormatterConstraintsNoInitialAdviceNoEmDash(t *testing.T) {
	due := "2026-12-11T08:30:00Z"
	payload := dispatch.DispatchPayload{
		ReportID:         "11111111-1111-1111-1111-111111111111",
		TicketCode:       "ILP-000123",
		LocationCategory: technician.SpecializationClassroom,
		PriorityScore:    4,
		DamageSummary:    "Proyektor kelas mati dan lampu indikator berkedip merah.",
		LocationNote:     "Gedung TULT lantai 3 ruang 3.04",
		MapsURL:          "https://www.google.com/maps?q=-6.973007,107.630310",
		ResponseDueAt:    &due,
	}

	msg := FormatGroupDispatchMessage(payload, "")
	for _, want := range []string{"ILP-000123", "4 - Tinggi", "Ruang Kelas", "Proyektor kelas mati", "Gedung TULT"} {
		if !strings.Contains(msg, want) {
			t.Errorf("group message missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(strings.ToLower(msg), "saran pemeriksaan") {
		t.Fatalf("group message must NOT contain saran pemeriksaan awal:\n%s", msg)
	}
	if strings.Contains(msg, "\u2014") {
		t.Fatalf("group message must NOT contain em dash:\n%s", msg)
	}

	kb := GroupDispatchKeyboard(payload.ReportID, payload.MapsURL, true)
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if len(btn.CallbackData) > 64 {
				t.Fatalf("callback_data exceeds 64 bytes: %q (%d)", btn.CallbackData, len(btn.CallbackData))
			}
			if btn.CallbackData != "" {
				if _, _, ok := ParseCallbackData(btn.CallbackData); !ok {
					t.Fatalf("failed to parse own callback_data %q", btn.CallbackData)
				}
			}
		}
	}

	// Without GPS, Google Maps button is hidden
	kbNoGPS := GroupDispatchKeyboard(payload.ReportID, "", true)
	for _, row := range kbNoGPS.InlineKeyboard {
		for _, btn := range row {
			if btn.URL != "" {
				t.Fatalf("unexpected Maps URL button when GPS is absent: %+v", btn)
			}
		}
	}
}

type fakeBotAPI struct {
	mu             sync.Mutex
	sentMessages   []SendMessageRequest
	sentPhotos     []SendPhotoRequest
	answers        []callbackAnswer
	editedTexts    []EditMessageTextRequest
	editedCaptions []EditMessageCaptionRequest
	memberStatus   map[int64]string // userID -> status
	files          map[string][]byte
	nextMsgID      int64
	sendErr        error
	updatesCh      chan []Update
	pollCount      atomic.Int64
}

type callbackAnswer struct {
	ID        string
	Text      string
	ShowAlert bool
}

func newFakeBotAPI() *fakeBotAPI {
	return &fakeBotAPI{
		memberStatus: make(map[int64]string),
		files:        make(map[string][]byte),
		nextMsgID:    100,
	}
}

func (f *fakeBotAPI) GetUpdates(ctx context.Context, _ int64, _ int) ([]Update, error) {
	f.pollCount.Add(1)
	if f.updatesCh == nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(30 * time.Millisecond):
			return nil, nil
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case upds := <-f.updatesCh:
		return upds, nil
	}
}

func (f *fakeBotAPI) SendMessage(_ context.Context, req SendMessageRequest) (Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return Message{}, f.sendErr
	}
	f.nextMsgID++
	f.sentMessages = append(f.sentMessages, req)
	return Message{MessageID: f.nextMsgID, Chat: Chat{ID: req.ChatID}, Text: req.Text}, nil
}

func (f *fakeBotAPI) SendPhoto(_ context.Context, req SendPhotoRequest) (Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return Message{}, f.sendErr
	}
	f.nextMsgID++
	f.sentPhotos = append(f.sentPhotos, req)
	return Message{MessageID: f.nextMsgID, Chat: Chat{ID: req.ChatID}, Caption: req.Caption, Photo: []PhotoSize{{FileID: "sent"}}}, nil
}

func (f *fakeBotAPI) EditMessageText(_ context.Context, req EditMessageTextRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.editedTexts = append(f.editedTexts, req)
	return nil
}

func (f *fakeBotAPI) EditMessageCaption(_ context.Context, req EditMessageCaptionRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.editedCaptions = append(f.editedCaptions, req)
	return nil
}

func (f *fakeBotAPI) EditMessageReplyMarkup(_ context.Context, _ int64, _ int64, _ *InlineKeyboardMarkup) error {
	return nil
}

func (f *fakeBotAPI) AnswerCallbackQuery(_ context.Context, callbackID string, text string, showAlert bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, callbackAnswer{ID: callbackID, Text: text, ShowAlert: showAlert})
	return nil
}

func (f *fakeBotAPI) GetChatMember(_ context.Context, _ int64, userID int64) (ChatMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.memberStatus[userID]
	if !ok {
		return ChatMember{Status: "member"}, nil
	}
	return ChatMember{Status: st}, nil
}

func (f *fakeBotAPI) GetFile(_ context.Context, fileID string) (FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[fileID]
	if !ok {
		return FileInfo{}, errors.New("file not found")
	}
	return FileInfo{FileID: fileID, FileSize: int64(len(data)), FilePath: "files/" + fileID}, nil
}

func (f *fakeBotAPI) DownloadFile(_ context.Context, filePath string, maxBytes int64) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimPrefix(filePath, "files/")
	data, ok := f.files[id]
	if !ok {
		return nil, errors.New("file not found")
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("file exceeds limit")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

type stubTechSvc struct {
	groupByChat map[int64]technician.TelegramGroup
}

func (s stubTechSvc) RedeemLinkCode(_ context.Context, _ string, _ int64, _ string, _ int64) (technician.Technician, error) {
	return technician.Technician{}, technician.ErrInvalidLinkCode
}
func (s stubTechSvc) GetByTelegramUserID(_ context.Context, _ int64) (technician.Technician, error) {
	return technician.Technician{}, technician.ErrTechnicianNotFound
}
func (s stubTechSvc) SetPendingAfterReport(_ context.Context, _ string, _ *string) error { return nil }
func (s stubTechSvc) GetTelegramGroupByChatID(_ context.Context, chatID int64) (technician.TelegramGroup, error) {
	if g, ok := s.groupByChat[chatID]; ok {
		return g, nil
	}
	return technician.TelegramGroup{}, technician.ErrTelegramGroupNotFound
}

func TestChatIDRestrictedToAuthorizedGroupAdmins(t *testing.T) {
	bot := newFakeBotAPI()
	bot.memberStatus[101] = "member"
	bot.memberStatus[202] = "administrator"
	bot.memberStatus[303] = "creator"

	h := NewHandler(bot, stubTechSvc{}, nil, nil, nil, nil, 5*1024*1024, nil)
	ctx := context.Background()

	// 1. Private chat -> rejected
	h.HandleUpdate(ctx, Update{
		UpdateID: 1,
		Message: &Message{
			MessageID: 1,
			Chat:      Chat{ID: 101, Type: "private"},
			From:      &User{ID: 101},
			Text:      "/chatid",
		},
	})
	if len(bot.sentMessages) != 1 || strings.Contains(bot.sentMessages[0].Text, "Chat ID   :") {
		t.Fatalf("private /chatid must be rejected, got: %+v", bot.sentMessages)
	}

	// 2. Regular group member -> rejected and chat_id NOT leaked
	h.HandleUpdate(ctx, Update{
		UpdateID: 2,
		Message: &Message{
			MessageID: 2,
			Chat:      Chat{ID: -100555999, Type: "supergroup", Title: "Grup Teknisi Kelas"},
			From:      &User{ID: 101},
			Text:      "/chatid",
		},
	})
	if len(bot.sentMessages) != 2 || strings.Contains(bot.sentMessages[1].Text, "-100555999") || !strings.Contains(bot.sentMessages[1].Text, "Akses ditolak") {
		t.Fatalf("regular member /chatid must be denied without exposing chat_id, got: %+v", bot.sentMessages[1])
	}

	// 3. Group administrator -> allowed
	h.HandleUpdate(ctx, Update{
		UpdateID: 3,
		Message: &Message{
			MessageID: 3,
			Chat:      Chat{ID: -100555999, Type: "supergroup", Title: "Grup Teknisi Kelas"},
			From:      &User{ID: 202},
			Text:      "/chatid",
		},
	})
	if len(bot.sentMessages) != 3 || !strings.Contains(bot.sentMessages[2].Text, "-100555999") {
		t.Fatalf("group admin /chatid must succeed, got: %+v", bot.sentMessages[2])
	}

	// 4. Anonymous group admin (sender_chat.id == chat.id) -> allowed
	h.HandleUpdate(ctx, Update{
		UpdateID: 4,
		Message: &Message{
			MessageID:  4,
			Chat:       Chat{ID: -100555999, Type: "supergroup", Title: "Grup Teknisi Kelas"},
			SenderChat: &Chat{ID: -100555999, Type: "supergroup"},
			Text:       "/chatid",
		},
	})
	if len(bot.sentMessages) != 4 || !strings.Contains(bot.sentMessages[3].Text, "-100555999") {
		t.Fatalf("anonymous group admin /chatid must succeed, got: %+v", bot.sentMessages[3])
	}
}

func TestTelegramPostgresEndToEndAndAdvisoryLock(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL telegram integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL telegram test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL telegram test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_tg_" + hex.EncodeToString(rnd[:])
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

	// --- Part A: Singleton Poller Advisory Lock & Failover ---
	t.Run("singleton_poller_advisory_lock", func(t *testing.T) {
		var lockKey int64 = 900000 + int64(rnd[0])*256 + int64(rnd[1])
		bot1 := newFakeBotAPI()
		bot2 := newFakeBotAPI()
		noopHandler := NewHandler(bot1, stubTechSvc{}, nil, nil, nil, nil, 5*1024*1024, nil)

		p1 := NewPoller(scopedDB, bot1, noopHandler, nil, PollerConfig{
			PollTimeout:     1 * time.Second,
			StandbyInterval: 40 * time.Millisecond,
			ErrorBackoff:    40 * time.Millisecond,
			AdvisoryLockKey: lockKey,
		})
		p2 := NewPoller(scopedDB, bot2, noopHandler, nil, PollerConfig{
			PollTimeout:     1 * time.Second,
			StandbyInterval: 40 * time.Millisecond,
			ErrorBackoff:    40 * time.Millisecond,
			AdvisoryLockKey: lockKey,
		})

		ctx1, cancel1 := context.WithCancel(ctx)
		ctx2, cancel2 := context.WithCancel(ctx)
		defer cancel2()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			p1.Run(ctx1)
		}()

		// Wait for p1 to start polling
		deadline := time.Now().Add(2 * time.Second)
		for bot1.pollCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if bot1.pollCount.Load() == 0 {
			cancel1()
			t.Fatal("poller 1 failed to acquire advisory lock and poll")
		}

		// Start p2 while p1 holds the lock -> p2 must stay on standby (0 polls)
		wg.Add(1)
		go func() {
			defer wg.Done()
			p2.Run(ctx2)
		}()
		time.Sleep(150 * time.Millisecond)
		if bot2.pollCount.Load() != 0 {
			cancel1()
			cancel2()
			t.Fatalf("poller 2 polled %d times while poller 1 held advisory lock", bot2.pollCount.Load())
		}

		// Stop p1 -> p2 acquires lock and begins polling
		cancel1()
		deadline = time.Now().Add(2 * time.Second)
		for bot2.pollCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if bot2.pollCount.Load() == 0 {
			cancel2()
			t.Fatal("poller 2 failed to take over advisory lock after poller 1 stopped")
		}
		cancel2()
		wg.Wait()
	})

	// --- Part B: Full Technician Workflow (Onboarding -> Dispatch -> Race Claim -> After Photo -> Complete) ---
	t.Run("full_telegram_workflow_and_concurrency", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		clk := clock.RealClock{}
		store, err := storage.NewLocalStorage(t.TempDir())
		if err != nil {
			t.Fatalf("NewLocalStorage: %v", err)
		}

		authRepo := auth.NewRepository(scopedDB.Pool())
		techRepo := technician.NewRepository(scopedDB.Pool())
		techSvc := technician.NewService(techRepo).WithClock(clk)
		attRepo := attachment.NewRepository(scopedDB)
		attSvc := attachment.NewService(attRepo, store, 5*1024*1024, 5)
		outboxRepo := notification.NewRepository(scopedDB, clk)
		dispatcher := dispatch.NewService(techSvc, outboxRepo, logger)
		repRepo := report.NewRepository(scopedDB)
		repSvc := report.NewService(repRepo, store, clk, report.DefaultSLAPolicy(), 5*1024*1024, 5).
			WithDispatcher(dispatcher, logger)

		bot := newFakeBotAPI()
		handler := NewHandler(bot, techSvc, repSvc, attSvc, outboxRepo, store, 5*1024*1024, logger)

		// Configure active CLASSROOM Telegram group
		classSpec := technician.SpecializationClassroom
		_, err = techSvc.UpsertTelegramGroupByAdmin(ctx, technician.AdminUpsertGroupInput{
			ChatID:         -100777111,
			Title:          "Grup Teknisi Ruang Kelas",
			Purpose:        technician.GroupPurposeTechnician,
			Specialization: &classSpec,
		})
		if err != nil {
			t.Fatalf("configure classroom group: %v", err)
		}

		// Create 5 CLASSROOM technicians (Telegram-only, no web account) and 1 PUBLIC_INFRASTRUCTURE technician
		classTechs := make([]technician.Technician, 5)
		for i := 0; i < 5; i++ {
			tech, err := techSvc.CreateByAdmin(ctx, technician.AdminCreateInput{
				FullName:       fmt.Sprintf("Teknisi Kelas %d", i+1),
				Specialization: technician.SpecializationClassroom,
			})
			if err != nil {
				t.Fatalf("create classroom tech %d: %v", i, err)
			}
			issue, err := techSvc.GenerateLinkCode(ctx, tech.ID)
			if err != nil {
				t.Fatalf("generate link code %d: %v", i, err)
			}
			tgUID := int64(5000 + i)
			// Group /start KODE must be rejected
			handler.HandleUpdate(ctx, Update{
				UpdateID: int64(10 + i),
				Message: &Message{
					MessageID: 1,
					Chat:      Chat{ID: -100777111, Type: "supergroup"},
					From:      &User{ID: tgUID, Username: fmt.Sprintf("tek%d", i)},
					Text:      "/start " + issue.Code,
				},
			})
			// Private DM /start KODE succeeds
			handler.HandleUpdate(ctx, Update{
				UpdateID: int64(20 + i),
				Message: &Message{
					MessageID: 2,
					Chat:      Chat{ID: tgUID, Type: "private"},
					From:      &User{ID: tgUID, Username: fmt.Sprintf("tek%d", i)},
					Text:      "/start " + issue.Code,
				},
			})
			linked, err := techSvc.GetByTelegramUserID(ctx, tgUID)
			if err != nil || linked.OnboardingStatus != technician.OnboardingActive {
				t.Fatalf("tech %d failed DM onboarding: %+v, %v", i, linked, err)
			}
			classTechs[i] = linked
		}

		infraTech, err := techSvc.CreateByAdmin(ctx, technician.AdminCreateInput{
			FullName:       "Teknisi Infra",
			Specialization: technician.SpecializationPublicInfrastructure,
		})
		if err != nil {
			t.Fatalf("create infra tech: %v", err)
		}
		infraIssue, _ := techSvc.GenerateLinkCode(ctx, infraTech.ID)
		handler.HandleUpdate(ctx, Update{
			UpdateID: 30,
			Message: &Message{
				MessageID: 3,
				Chat:      Chat{ID: 6000, Type: "private"},
				From:      &User{ID: 6000, Username: "infra1"},
				Text:      "/start " + infraIssue.Code,
			},
		})

		// Create reporter, report, and AI classify -> DISPATCHED (enqueues outbox automatically)
		passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)
		reporter, err := authRepo.CreateUser(ctx, "pelapor.rahasia@campus.local", string(passHash), "Nama Rahasia Pelapor", auth.RoleReporter)
		if err != nil {
			t.Fatalf("create reporter: %v", err)
		}
		locNote := "Gedung TULT ruang 2.01"
		lat, lng := -6.973007, 107.630310
		createdRep, err := repSvc.Create(ctx, reporter, report.CreateReportInput{
			Description:  "AC di ruang kelas 2.01 bocor parah dan menetes ke meja mahasiswa.",
			LocationNote: &locNote,
			Latitude:     &lat,
			Longitude:    &lng,
			Photos: []report.IncomingAttachment{{
				OriginalFilename: "before.jpg",
				Reader:           bytes.NewReader(minimalValidJPEG()),
				DeclaredSize:     int64(len(minimalValidJPEG())),
			}},
		})
		if err != nil {
			t.Fatalf("create report: %v", err)
		}
		applied, dispatchedRep, err := repSvc.ApplyAIClassification(ctx, report.AIClassificationInput{
			ReportID:         createdRep.ID,
			LocationCategory: technician.SpecializationClassroom,
			PriorityScore:    4,
			DamageSummary:    "AC ruang kelas bocor menetes ke meja.",
			PriorityReason:   "Mengganggu perkuliahan di ruang kelas.",
		})
		if err != nil || !applied || dispatchedRep.Status != report.StatusDispatched {
			t.Fatalf("ApplyAIClassification: applied=%v status=%s err=%v", applied, dispatchedRep.Status, err)
		}

		// Simulate transient Telegram failure in outbox -> report status MUST remain DISPATCHED
		bot.sendErr = &APIError{Method: "sendPhoto", StatusCode: 503, Description: "service unavailable", Permanent: false}
		outboxRunner := notification.NewRunner(outboxRepo, NewOutboxSender(bot, store, 5*1024*1024, logger), logger, notification.RunnerConfig{
			WorkerID:  "test-outbox-1",
			RetryBase: 1 * time.Millisecond,
			RetryMax:  5 * time.Millisecond,
		})
		if _, err := outboxRunner.ProcessNext(ctx); err != nil {
			t.Fatalf("outbox attempt 1: %v", err)
		}
		afterOutboxErr, err := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if err != nil || afterOutboxErr.Status != report.StatusDispatched {
			t.Fatalf("outbox failure must NOT alter report status, got %s (err=%v)", afterOutboxErr.Status, err)
		}

		// Recover Telegram -> outbox retry delivers photo message to CLASSROOM group
		time.Sleep(15 * time.Millisecond)
		bot.sendErr = nil
		if _, err := outboxRunner.ProcessNext(ctx); err != nil {
			t.Fatalf("outbox retry: %v", err)
		}
		if len(bot.sentPhotos) != 1 || bot.sentPhotos[0].ChatID != -100777111 {
			t.Fatalf("expected 1 photo sent to CLASSROOM group -100777111, got %+v", bot.sentPhotos)
		}
		if strings.Contains(bot.sentPhotos[0].Caption, "pelapor.rahasia") || strings.Contains(bot.sentPhotos[0].Caption, "Nama Rahasia") {
			t.Fatalf("group message leaked reporter PII: %s", bot.sentPhotos[0].Caption)
		}

		// PUBLIC_INFRASTRUCTURE technician trying to claim CLASSROOM report -> rejected
		handler.HandleUpdate(ctx, Update{
			UpdateID: 40,
			CallbackQuery: &CallbackQuery{
				ID:   "cb-wrong-spec",
				From: User{ID: 6000},
				Message: &Message{
					MessageID: 101,
					Chat:      Chat{ID: -100777111, Type: "supergroup"},
					Photo:     []PhotoSize{{FileID: "sent"}},
				},
				Data: FormatCallbackData(ActionClaim, createdRep.ID),
			},
		})
		// Must not be claimed
		stillDisp, _ := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if stillDisp.Status != report.StatusDispatched {
			t.Fatalf("wrong specialization claim must not transition report, got %s", stillDisp.Status)
		}

		// 5 CLASSROOM technicians race to claim concurrently -> strictly 1 wins
		var raceWG sync.WaitGroup
		for i := 0; i < 5; i++ {
			raceWG.Add(1)
			go func(idx int) {
				defer raceWG.Done()
				handler.HandleUpdate(ctx, Update{
					UpdateID: int64(50 + idx),
					CallbackQuery: &CallbackQuery{
						ID:   fmt.Sprintf("cb-race-%d", idx),
						From: User{ID: int64(5000 + idx)},
						Message: &Message{
							MessageID: 101,
							Chat:      Chat{ID: -100777111, Type: "supergroup"},
							Photo:     []PhotoSize{{FileID: "sent"}},
						},
						Data: FormatCallbackData(ActionClaim, createdRep.ID),
					},
				})
			}(i)
		}
		raceWG.Wait()

		claimedRep, err := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if err != nil || claimedRep.Status != report.StatusAssigned || claimedRep.AssignedTechnicianID == nil {
			t.Fatalf("after concurrent claim: status=%s assignee=%v err=%v", claimedRep.Status, claimedRep.AssignedTechnicianID, err)
		}

		// Find winning technician's Telegram user ID
		var winnerTG int64
		for _, ct := range classTechs {
			if ct.ID == *claimedRep.AssignedTechnicianID {
				winnerTG = *ct.TelegramUserID
				break
			}
		}
		if winnerTG == 0 {
			t.Fatal("failed to locate winning technician")
		}

		// Winner starts work (ASSIGNED -> IN_PROGRESS)
		handler.HandleUpdate(ctx, Update{
			UpdateID: 60,
			CallbackQuery: &CallbackQuery{
				ID:      "cb-start",
				From:    User{ID: winnerTG},
				Message: &Message{MessageID: 200, Chat: Chat{ID: winnerTG, Type: "private"}},
				Data:    FormatCallbackData(ActionStartWork, createdRep.ID),
			},
		})
		inProg, _ := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if inProg.Status != report.StatusInProgress {
			t.Fatalf("after StartWork: status=%s, want IN_PROGRESS", inProg.Status)
		}

		// Attempting Complete BEFORE AFTER photo -> blocked (AFTER_PHOTO_REQUIRED)
		handler.HandleUpdate(ctx, Update{
			UpdateID: 61,
			CallbackQuery: &CallbackQuery{
				ID:      "cb-complete-early",
				From:    User{ID: winnerTG},
				Message: &Message{MessageID: 200, Chat: Chat{ID: winnerTG, Type: "private"}},
				Data:    FormatCallbackData(ActionComplete, createdRep.ID),
			},
		})
		stillInProg, _ := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if stillInProg.Status != report.StatusInProgress {
			t.Fatalf("complete without AFTER photo must be rejected, got %s", stillInProg.Status)
		}

		// Click "Kirim Foto After" -> sets pending_after_report_id in DB
		handler.HandleUpdate(ctx, Update{
			UpdateID: 62,
			CallbackQuery: &CallbackQuery{
				ID:      "cb-after",
				From:    User{ID: winnerTG},
				Message: &Message{MessageID: 200, Chat: Chat{ID: winnerTG, Type: "private"}},
				Data:    FormatCallbackData(ActionAfterPhoto, createdRep.ID),
			},
		})

		// Send fake non-image file (text disguised as .jpg) -> rejected by magic bytes
		bot.files["fake-txt"] = []byte("not a real jpeg file at all")
		handler.HandleUpdate(ctx, Update{
			UpdateID: 63,
			Message: &Message{
				MessageID: 201,
				Chat:      Chat{ID: winnerTG, Type: "private"},
				From:      &User{ID: winnerTG},
				Document:  &Document{FileID: "fake-txt", FileName: "fake.jpg", FileSize: 27},
			},
		})
		// Complete must still fail because fake file was NOT saved
		handler.HandleUpdate(ctx, Update{
			UpdateID: 64,
			CallbackQuery: &CallbackQuery{
				ID:      "cb-complete-after-fake",
				From:    User{ID: winnerTG},
				Message: &Message{MessageID: 200, Chat: Chat{ID: winnerTG, Type: "private"}},
				Data:    FormatCallbackData(ActionComplete, createdRep.ID),
			},
		})
		stillInProg2, _ := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if stillInProg2.Status != report.StatusInProgress {
			t.Fatalf("complete after invalid file must still be rejected, got %s", stillInProg2.Status)
		}

		// Send valid JPEG AFTER photo -> saved to storage & DB, confirmation sent to technician
		bot.files["valid-after-jpg"] = minimalValidJPEG()
		beforeMsgCount := len(bot.sentMessages)
		handler.HandleUpdate(ctx, Update{
			UpdateID: 65,
			Message: &Message{
				MessageID: 202,
				Chat:      Chat{ID: winnerTG, Type: "private"},
				From:      &User{ID: winnerTG},
				Photo:     []PhotoSize{{FileID: "valid-after-jpg", Width: 800, Height: 600, FileSize: int64(len(minimalValidJPEG()))}},
			},
		})
		if len(bot.sentMessages) <= beforeMsgCount || !strings.Contains(bot.sentMessages[len(bot.sentMessages)-1].Text, "berhasil disimpan") {
			t.Fatalf("expected AFTER photo saved confirmation message, got %+v", bot.sentMessages[beforeMsgCount:])
		}

		// Complete now succeeds -> COMPLETED
		handler.HandleUpdate(ctx, Update{
			UpdateID: 66,
			CallbackQuery: &CallbackQuery{
				ID:      "cb-complete-ok",
				From:    User{ID: winnerTG},
				Message: &Message{MessageID: 200, Chat: Chat{ID: winnerTG, Type: "private"}},
				Data:    FormatCallbackData(ActionComplete, createdRep.ID),
			},
		})
		completedRep, _ := repRepo.GetByID(ctx, createdRep.ID, clk.Now())
		if completedRep.Status != report.StatusCompleted {
			t.Fatalf("expected COMPLETED after valid AFTER photo, got %s", completedRep.Status)
		}
	})
}

type linkRedeemStubTechSvc struct {
	stubTechSvc
	byCode map[string]technician.Technician
	byUser map[int64]technician.Technician
}

func (s linkRedeemStubTechSvc) RedeemLinkCode(_ context.Context, code string, _ int64, _ string, _ int64) (technician.Technician, error) {
	if tech, ok := s.byCode[code]; ok {
		return tech, nil
	}
	return technician.Technician{}, technician.ErrInvalidLinkCode
}

func (s linkRedeemStubTechSvc) GetByTelegramUserID(_ context.Context, userID int64) (technician.Technician, error) {
	if tech, ok := s.byUser[userID]; ok {
		return tech, nil
	}
	return technician.Technician{}, technician.ErrTechnicianNotFound
}

func TestStartCommandRepliesWithSpecializationGroupInviteLink(t *testing.T) {
	const (
		classroomInvite = "https://t.me/+DummyClassroomInviteLink"
		infraInvite     = "https://t.me/+DummyInfraInviteLink"
	)

	techClass := technician.Technician{
		ID:               "11111111-1111-4111-8111-111111111111",
		FullName:         "Budi Kelas",
		Specialization:   technician.SpecializationClassroom,
		IsActive:         true,
		OnboardingStatus: technician.OnboardingActive,
	}
	techInfra := technician.Technician{
		ID:               "22222222-2222-4222-8222-222222222222",
		FullName:         "Siti Infra",
		Specialization:   technician.SpecializationPublicInfrastructure,
		IsActive:         true,
		OnboardingStatus: technician.OnboardingActive,
	}

	techSvc := linkRedeemStubTechSvc{
		byCode: map[string]technician.Technician{
			"CODE-CLASS": techClass,
			"CODE-INFRA": techInfra,
		},
		byUser: map[int64]technician.Technician{
			1001: techClass,
		},
	}

	bot := newFakeBotAPI()
	h := NewHandler(bot, techSvc, nil, nil, nil, nil, 0, nil).
		WithGroupInviteURLs(classroomInvite, infraInvite)

	// 1. Classroom technician redeems activation code -> gets classroom group link + button only
	h.HandleUpdate(context.Background(), Update{
		UpdateID: 1,
		Message: &Message{
			MessageID: 10,
			Chat:      Chat{ID: 1001, Type: "private"},
			From:      &User{ID: 1001, Username: "budi_kelas"},
			Text:      "/start CODE-CLASS",
		},
	})
	if len(bot.sentMessages) != 1 {
		t.Fatalf("sentMessages = %d, want 1", len(bot.sentMessages))
	}
	msgClass := bot.sentMessages[0]
	if !strings.Contains(msgClass.Text, classroomInvite) || strings.Contains(msgClass.Text, infraInvite) {
		t.Fatalf("classroom activation reply mismatch: %s", msgClass.Text)
	}
	if msgClass.ReplyMarkup == nil || len(msgClass.ReplyMarkup.InlineKeyboard) != 1 || msgClass.ReplyMarkup.InlineKeyboard[0][0].URL != classroomInvite {
		t.Fatalf("expected inline join button for classroom invite, got %+v", msgClass.ReplyMarkup)
	}

	// 2. Public Infrastructure technician redeems activation code -> gets infrastructure group link + button only
	h.HandleUpdate(context.Background(), Update{
		UpdateID: 2,
		Message: &Message{
			MessageID: 11,
			Chat:      Chat{ID: 1002, Type: "private"},
			From:      &User{ID: 1002, Username: "siti_infra"},
			Text:      "/start CODE-INFRA",
		},
	})
	if len(bot.sentMessages) != 2 {
		t.Fatalf("sentMessages = %d, want 2", len(bot.sentMessages))
	}
	msgInfra := bot.sentMessages[1]
	if !strings.Contains(msgInfra.Text, infraInvite) || strings.Contains(msgInfra.Text, classroomInvite) {
		t.Fatalf("infra activation reply mismatch: %s", msgInfra.Text)
	}
	if msgInfra.ReplyMarkup == nil || len(msgInfra.ReplyMarkup.InlineKeyboard) != 1 || msgInfra.ReplyMarkup.InlineKeyboard[0][0].URL != infraInvite {
		t.Fatalf("expected inline join button for infra invite, got %+v", msgInfra.ReplyMarkup)
	}

	// 3. Already active technician sends /start -> also receives their specialization invite link
	h.HandleUpdate(context.Background(), Update{
		UpdateID: 3,
		Message: &Message{
			MessageID: 12,
			Chat:      Chat{ID: 1001, Type: "private"},
			From:      &User{ID: 1001, Username: "budi_kelas"},
			Text:      "/start",
		},
	})
	if len(bot.sentMessages) != 3 || !strings.Contains(bot.sentMessages[2].Text, classroomInvite) {
		t.Fatalf("already-active /start reply should include classroom invite link, got %+v", bot.sentMessages)
	}

	// 4. Without configured invite URLs, activation succeeds cleanly with nil ReplyMarkup
	botNoLink := newFakeBotAPI()
	hNoLink := NewHandler(botNoLink, techSvc, nil, nil, nil, nil, 0, nil)
	hNoLink.HandleUpdate(context.Background(), Update{
		UpdateID: 4,
		Message: &Message{
			MessageID: 13,
			Chat:      Chat{ID: 1001, Type: "private"},
			From:      &User{ID: 1001},
			Text:      "/start CODE-CLASS",
		},
	})
	if len(botNoLink.sentMessages) != 1 || botNoLink.sentMessages[0].ReplyMarkup != nil {
		t.Fatalf("expected clean reply without inline markup when invite links unset, got %+v", botNoLink.sentMessages)
	}
}
