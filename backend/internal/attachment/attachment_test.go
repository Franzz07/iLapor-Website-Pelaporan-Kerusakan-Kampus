package attachment

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/internal/storage"
	"ilapor/backend/migrations"
)

var (
	validJPEGBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0xFF, 0xD9}
	validPNGBytes  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R', 0x00}
	validWebPBytes = []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
)

// memoryAttachmentStore implements Store and auth.Store in memory for unit & fault-injection tests.
type memoryAttachmentStore struct {
	mu         sync.Mutex
	users      map[string]auth.User
	byEmail    map[string]string
	sessions   map[string]auth.Session
	techByUser map[string]struct {
		id       string
		isActive bool
	}
	reports     map[string]ReportAccessInfo
	attachments map[string]Attachment
	forceDBErr  error
}

func newMemoryAttachmentStore() *memoryAttachmentStore {
	return &memoryAttachmentStore{
		users:    make(map[string]auth.User),
		byEmail:  make(map[string]string),
		sessions: make(map[string]auth.Session),
		techByUser: make(map[string]struct {
			id       string
			isActive bool
		}),
		reports:     make(map[string]ReportAccessInfo),
		attachments: make(map[string]Attachment),
	}
}

func (m *memoryAttachmentStore) SetForceDBErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forceDBErr = err
}

func (m *memoryAttachmentStore) CreateUser(_ context.Context, email, passwordHash, fullName, role string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	norm := strings.ToLower(strings.TrimSpace(email))
	if _, exists := m.byEmail[norm]; exists {
		return auth.User{}, auth.ErrEmailTaken
	}
	now := time.Now().UTC()
	u := auth.User{
		ID:           fmt.Sprintf("user-%d", len(m.users)+1),
		Email:        norm,
		PasswordHash: passwordHash,
		FullName:     fullName,
		Role:         role,
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.users[u.ID] = u
	m.byEmail[norm] = u.ID
	return u, nil
}

func (m *memoryAttachmentStore) SeedAdminIdempotent(ctx context.Context, email, passwordHash, fullName string) (bool, auth.User, error) {
	u, err := m.CreateUser(ctx, email, passwordHash, fullName, auth.RoleAdmin)
	if err != nil {
		return false, auth.User{}, err
	}
	return true, u, nil
}

func (m *memoryAttachmentStore) GetUserByEmail(_ context.Context, email string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return auth.User{}, auth.ErrInvalidCredentials
	}
	return m.users[id], nil
}

func (m *memoryAttachmentStore) GetUserByID(_ context.Context, id string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return auth.User{}, auth.ErrSessionNotFound
	}
	return u, nil
}

func (m *memoryAttachmentStore) CreateSession(_ context.Context, s auth.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[hex.EncodeToString(s.TokenHash)] = s
	return nil
}

func (m *memoryAttachmentStore) GetSessionWithUser(_ context.Context, tokenHash []byte) (auth.Session, auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[hex.EncodeToString(tokenHash)]
	if !ok {
		return auth.Session{}, auth.User{}, auth.ErrSessionNotFound
	}
	u, ok := m.users[s.UserID]
	if !ok {
		return auth.Session{}, auth.User{}, auth.ErrSessionNotFound
	}
	return s, u, nil
}

func (m *memoryAttachmentStore) DeleteSession(_ context.Context, tokenHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hex.EncodeToString(tokenHash))
	return nil
}

func (m *memoryAttachmentStore) AddTechnician(userID, techID string, isActive bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.techByUser[userID] = struct {
		id       string
		isActive bool
	}{id: techID, isActive: isActive}
}

func (m *memoryAttachmentStore) AddReport(rep ReportAccessInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reports[rep.ID] = rep
}

func (m *memoryAttachmentStore) GetReportAccessInfo(_ context.Context, reportID string) (ReportAccessInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return ReportAccessInfo{}, ErrReportNotFound
	}
	return rep, nil
}

func (m *memoryAttachmentStore) GetTechnicianByUserID(_ context.Context, userID string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.techByUser[userID]
	if !ok {
		return "", false, ErrForbiddenReportAccess
	}
	return t.id, t.isActive, nil
}

func (m *memoryAttachmentStore) CountByReportAndKind(_ context.Context, reportID, kind string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, a := range m.attachments {
		if a.ReportID == reportID && a.Kind == kind {
			count++
		}
	}
	return count, nil
}

func (m *memoryAttachmentStore) SaveWithLimitTx(_ context.Context, maxFiles int, rec CreateRecord) (Attachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceDBErr != nil {
		return Attachment{}, m.forceDBErr
	}
	rep, ok := m.reports[rec.ReportID]
	if !ok {
		return Attachment{}, ErrReportNotFound
	}
	switch rec.Kind {
	case KindBefore:
		if rec.UploadedByUserID == nil || rep.ReporterID != *rec.UploadedByUserID {
			return Attachment{}, ErrForbiddenReportAccess
		}
	case KindAfter:
		if rec.UploadedByTechnicianID == nil || *rec.UploadedByTechnicianID == "" {
			return Attachment{}, ErrForbiddenReportAccess
		}
		techID := *rec.UploadedByTechnicianID
		techActive := false
		for _, t := range m.techByUser {
			if t.id == techID && t.isActive {
				techActive = true
				break
			}
		}
		if !techActive || !rep.IsConsistentlyAssignedTo(techID) {
			return Attachment{}, ErrForbiddenReportAccess
		}
	default:
		return Attachment{}, ErrForbiddenReportAccess
	}
	count := 0
	for _, a := range m.attachments {
		if a.ReportID == rec.ReportID && a.Kind == rec.Kind {
			count++
		}
	}
	if count >= maxFiles {
		return Attachment{}, ErrTooManyAttachments
	}
	att := Attachment{
		ID:                     fmt.Sprintf("att-%d", len(m.attachments)+1),
		ReportID:               rec.ReportID,
		Kind:                   rec.Kind,
		StorageKey:             rec.StorageKey,
		OriginalFilename:       rec.OriginalFilename,
		MimeType:               rec.MimeType,
		SizeBytes:              rec.SizeBytes,
		SHA256:                 append([]byte(nil), rec.SHA256...),
		Source:                 rec.Source,
		UploadedByUserID:       rec.UploadedByUserID,
		UploadedByTechnicianID: rec.UploadedByTechnicianID,
		CreatedAt:              time.Now().UTC(),
	}
	att.PopulateURL()
	m.attachments[att.ID] = att
	return att, nil
}

func (m *memoryAttachmentStore) ListByReport(_ context.Context, reportID string) ([]Attachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Attachment, 0)
	for _, a := range m.attachments {
		if a.ReportID == reportID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (m *memoryAttachmentStore) GetByID(_ context.Context, reportID, attachmentID string) (Attachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.attachments[attachmentID]
	if !ok || a.ReportID != reportID {
		return Attachment{}, ErrAttachmentNotFound
	}
	return a, nil
}

func (m *memoryAttachmentStore) DeleteByID(_ context.Context, reportID, attachmentID string, keepOneBefore bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.attachments[attachmentID]
	if !ok || a.ReportID != reportID {
		return "", ErrAttachmentNotFound
	}
	if keepOneBefore && a.Kind == KindBefore {
		beforeCount := 0
		for _, item := range m.attachments {
			if item.ReportID == reportID && item.Kind == KindBefore {
				beforeCount++
			}
		}
		if beforeCount <= 1 {
			return "", ErrLastEvidence
		}
	}
	delete(m.attachments, attachmentID)
	return a.StorageKey, nil
}

// failingStorage wraps a real Storage and allows injecting Put errors.
type failingStorage struct {
	storage.Storage
	failPut bool
}

func (f *failingStorage) Put(ctx context.Context, key string, r io.Reader) error {
	if f.failPut {
		return errors.New("simulated disk I/O error during storage Put")
	}
	return f.Storage.Put(ctx, key, r)
}

func buildMultipartRequest(t *testing.T, method, path, filename, contentType string, content []byte, cookie *http.Cookie, extraHeaders map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("Write part: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}

	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://localhost:3000")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	return req
}

func countFilesInDir(dir string) int {
	count := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".healthcheck-") || strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		count++
		return nil
	})
	return count
}

func runAttachmentTestSuite(
	t *testing.T,
	authStore auth.Store,
	attStore Store,
	seedFixtures func(ctx context.Context, reporter1ID, reporter2ID, assignedTechUserID, unassignedTechUserID string) (reportID string, assignedTechID string),
	setForceDBErr func(err error),
) {
	t.Helper()
	uploadDir := t.TempDir()
	localStore, err := storage.NewLocalStorage(uploadDir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}
	wrapStore := &failingStorage{Storage: localStore}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	authSvc := auth.NewService(authStore, clock.RealClock{}, 2*time.Hour)
	maxBytes := int64(2048) // 2 KB limit for fast boundary testing
	maxFiles := 3
	attSvc := NewService(attStore, wrapStore, maxBytes, maxFiles)
	attHandler := NewHandler(attSvc, authSvc, logger)

	mux := http.NewServeMux()
	attHandler.RegisterRoutes(mux)
	server := httpx.StandardMiddleware(logger, auth.ValidateCSRFOrigin([]string{"http://localhost:3000"}, mux))

	ctx := context.Background()
	passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)

	adminUser, _ := authStore.CreateUser(ctx, "admin.att@campus.local", string(passHash), "Admin", auth.RoleAdmin)
	reporter1, _ := authStore.CreateUser(ctx, "rep1.att@campus.local", string(passHash), "Reporter 1", auth.RoleReporter)
	reporter2, _ := authStore.CreateUser(ctx, "rep2.att@campus.local", string(passHash), "Reporter 2", auth.RoleReporter)
	techAssignedUser, _ := authStore.CreateUser(ctx, "tech1.att@campus.local", string(passHash), "Tech Assigned", auth.RoleTechnician)
	techOtherUser, _ := authStore.CreateUser(ctx, "tech2.att@campus.local", string(passHash), "Tech Other", auth.RoleTechnician)

	reportID, _ := seedFixtures(ctx, reporter1.ID, reporter2.ID, techAssignedUser.ID, techOtherUser.ID)

	loginCookie := func(email string) *http.Cookie {
		rawTok, _, _, err := authSvc.Login(ctx, email, "StrongPass#2026!", "test", "127.0.0.1")
		if err != nil {
			t.Fatalf("login(%s): %v", email, err)
		}
		return &http.Cookie{Name: auth.SessionCookieName, Value: rawTok}
	}

	adminCookie := loginCookie(adminUser.Email)
	rep1Cookie := loginCookie(reporter1.Email)
	rep2Cookie := loginCookie(reporter2.Email)
	techAssignedCookie := loginCookie(techAssignedUser.Email)
	techOtherCookie := loginCookie(techOtherUser.Email)

	var jpegAttID, pngAttID, webpAttID string

	// 1. Upload JPEG valid
	t.Run("1_upload_valid_jpeg", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "ac_rusak.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.MimeType != MimeJPEG || resp.Data.Kind != KindBefore || resp.Data.SizeBytes != len(validJPEGBytes) {
			t.Fatalf("unexpected attachment: %+v", resp.Data)
		}
		if strings.Contains(rec.Body.String(), "before/") {
			t.Fatalf("response leaked internal storage key: %s", rec.Body.String())
		}
		jpegAttID = resp.Data.ID
	})

	// 2. Upload PNG valid
	t.Run("2_upload_valid_png", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "kursi.png", "image/png", validPNGBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.MimeType != MimePNG {
			t.Fatalf("mime = %q, want image/png", resp.Data.MimeType)
		}
		pngAttID = resp.Data.ID
	})

	// 3. Upload WebP valid
	t.Run("3_upload_valid_webp", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "lampu.webp", "image/webp", validWebPBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.MimeType != MimeWebP {
			t.Fatalf("mime = %q, want image/webp", resp.Data.MimeType)
		}
		webpAttID = resp.Data.ID
	})

	// 9. Upload exceeding maximum number of files per report (already 3 BEFORE photos uploaded)
	t.Run("9_upload_exceeding_max_files_per_report", func(t *testing.T) {
		filesBefore := countFilesInDir(uploadDir)
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "fourth.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("4th BEFORE upload status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("file count on disk changed from %d to %d after maxFiles rejection", filesBefore, got)
		}
	})

	// Delete the 3rd BEFORE photo so remaining BEFORE upload tests can use the slot
	t.Run("delete_third_before_photo_to_free_slot", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/reports/"+reportID+"/attachments/"+webpAttID, nil)
		req.Header.Set("Origin", "http://localhost:3000")
		req.AddCookie(rep1Cookie)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("delete status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	// 4. Upload empty file
	t.Run("4_upload_empty_file_rejected", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "empty.jpg", "image/jpeg", []byte{}, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty file status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	// 5. Upload file with fake extension (.jpg containing HTML/script)
	t.Run("5_upload_fake_extension_rejected", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "exploit.jpg", "application/octet-stream", []byte("<script>alert(1)</script>"), rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("fake extension status = %d, want 400", rec.Code)
		}
	})

	// 6. Upload file with fake Content-Type header (image/jpeg header with plain text payload)
	t.Run("6_upload_fake_content_type_rejected", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "not_an_image.bin", "image/jpeg", []byte("plain text pretending to be jpeg"), rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("fake content-type status = %d, want 400", rec.Code)
		}
	})

	// 7. Upload unsupported file format (GIF / PDF)
	t.Run("7_upload_unsupported_format_rejected", func(t *testing.T) {
		gifBytes := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\xff\xff\xff\x00\x00\x00!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "anim.gif", "image/gif", gifBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GIF upload status = %d, want 400", rec.Code)
		}
	})

	// 8. Upload exceeding maximum file size (even when Content-Length is manipulated)
	t.Run("8_upload_exceeding_max_bytes_rejected_without_orphan", func(t *testing.T) {
		filesBefore := countFilesInDir(uploadDir)
		oversizedJPEG := make([]byte, int(maxBytes)+512)
		copy(oversizedJPEG, validJPEGBytes)

		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "huge.jpg", "image/jpeg", oversizedJPEG, rep1Cookie, nil)
		// Simulate manipulated smaller Content-Length header
		req.Header.Set("Content-Length", "128")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized upload status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("orphan file left on disk after oversized upload: before=%d after=%d", filesBefore, got)
		}
	})

	// 10. Filename containing path traversal (`../../etc/passwd.jpg`)
	t.Run("10_filename_with_path_traversal_sanitized_and_stored_safely", func(t *testing.T) {
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "../../../../etc/passwd.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if strings.Contains(resp.Data.OriginalFilename, "..") || strings.Contains(resp.Data.OriginalFilename, "/") {
			t.Fatalf("OriginalFilename was not sanitized: %q", resp.Data.OriginalFilename)
		}
		storedAtt, err := attStore.GetByID(ctx, reportID, resp.Data.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if !strings.HasPrefix(storedAtt.StorageKey, "before/") || strings.Contains(storedAtt.StorageKey, "passwd") {
			t.Fatalf("StorageKey used client filename instead of UUID: %q", storedAtt.StorageKey)
		}
		// Clean up this test attachment so slot stays free
		_ = attSvc.Delete(ctx, reporter1, reportID, resp.Data.ID)
	})

	// 11. Two uploads with identical filename and content never overwrite each other
	t.Run("11_two_identical_uploads_get_unique_storage_keys", func(t *testing.T) {
		att1, err := attStore.GetByID(ctx, reportID, jpegAttID)
		if err != nil {
			t.Fatalf("GetByID att1: %v", err)
		}
		req := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "ac_rusak.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201", rec.Code)
		}
		var resp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		att2, err := attStore.GetByID(ctx, reportID, resp.Data.ID)
		if err != nil {
			t.Fatalf("GetByID att2: %v", err)
		}
		if att1.StorageKey == att2.StorageKey {
			t.Fatalf("expected distinct UUID storage keys, both got %q", att1.StorageKey)
		}
		_ = attSvc.Delete(ctx, reporter1, reportID, resp.Data.ID)
	})

	// 12. Reporter uploads and views/downloads attachment on their own report
	t.Run("12_reporter_views_and_downloads_own_report_attachment", func(t *testing.T) {
		listReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments", nil)
		listReq.AddCookie(rep1Cookie)
		listRec := httptest.NewRecorder()
		server.ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200", listRec.Code)
		}

		dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+jpegAttID, nil)
		dlReq.AddCookie(rep1Cookie)
		dlRec := httptest.NewRecorder()
		server.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusOK {
			t.Fatalf("download status = %d, want 200", dlRec.Code)
		}
		if dlRec.Header().Get("Content-Type") != MimeJPEG {
			t.Errorf("Content-Type = %q, want %q", dlRec.Header().Get("Content-Type"), MimeJPEG)
		}
		if dlRec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", dlRec.Header().Get("X-Content-Type-Options"))
		}
		if !bytes.Equal(dlRec.Body.Bytes(), validJPEGBytes) {
			t.Fatalf("downloaded bytes mismatch")
		}
	})

	// 13. Reporter attempts to upload/access attachment on another user's report -> 403 FORBIDDEN
	t.Run("13_reporter_cannot_access_other_users_report", func(t *testing.T) {
		upReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "sneak.jpg", "image/jpeg", validJPEGBytes, rep2Cookie, nil)
		upRec := httptest.NewRecorder()
		server.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusForbidden {
			t.Fatalf("other reporter upload status = %d, want 403", upRec.Code)
		}

		dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+jpegAttID, nil)
		dlReq.AddCookie(rep2Cookie)
		dlRec := httptest.NewRecorder()
		server.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusForbidden {
			t.Fatalf("other reporter download status = %d, want 403", dlRec.Code)
		}
	})

	// 14. Technician attempts to upload AFTER photo to a report NOT assigned to them -> 403 FORBIDDEN
	t.Run("14_unassigned_technician_cannot_upload_after_photo", func(t *testing.T) {
		upReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/after", "after.jpg", "image/jpeg", validJPEGBytes, techOtherCookie, nil)
		upRec := httptest.NewRecorder()
		server.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusForbidden {
			t.Fatalf("unassigned tech upload status = %d, want 403 (body=%s)", upRec.Code, upRec.Body.String())
		}
	})

	// 15. Assigned Technician uploads AFTER photo and views/downloads attachments on their assigned report
	t.Run("15_assigned_technician_uploads_after_photo_and_views", func(t *testing.T) {
		upReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/after", "fixed_ac.png", "image/png", validPNGBytes, techAssignedCookie, nil)
		upRec := httptest.NewRecorder()
		server.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusCreated {
			t.Fatalf("assigned tech upload status = %d, want 201 (body=%s)", upRec.Code, upRec.Body.String())
		}
		var resp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(upRec.Body.Bytes(), &resp)
		if resp.Data.Kind != KindAfter || resp.Data.UploadedByTechnicianID == nil {
			t.Fatalf("expected AFTER attachment with UploadedByTechnicianID, got %+v", resp.Data)
		}

		dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+resp.Data.ID, nil)
		dlReq.AddCookie(techAssignedCookie)
		dlRec := httptest.NewRecorder()
		server.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusOK {
			t.Fatalf("assigned tech download status = %d, want 200", dlRec.Code)
		}
	})

	// 16. Unauthenticated user attempts upload -> 401 UNAUTHENTICATED
	t.Run("16_unauthenticated_upload_rejected", func(t *testing.T) {
		upReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "anon.jpg", "image/jpeg", validJPEGBytes, nil, nil)
		upRec := httptest.NewRecorder()
		server.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated upload status = %d, want 401", upRec.Code)
		}
	})

	// 17. Download attachment without authorization -> 401 & 403
	t.Run("17_unauthorized_download_rejected", func(t *testing.T) {
		anonReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+jpegAttID, nil)
		anonRec := httptest.NewRecorder()
		server.ServeHTTP(anonRec, anonReq)
		if anonRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated download status = %d, want 401", anonRec.Code)
		}

		otherTechReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+jpegAttID, nil)
		otherTechReq.AddCookie(techOtherCookie)
		otherTechRec := httptest.NewRecorder()
		server.ServeHTTP(otherTechRec, otherTechReq)
		if otherTechRec.Code != http.StatusForbidden {
			t.Fatalf("unassigned tech download status = %d, want 403", otherTechRec.Code)
		}
	})

	// 18. Storage failure during upload -> 500 INTERNAL_ERROR, no DB row created
	t.Run("18_storage_failure_during_upload_leaves_no_db_record", func(t *testing.T) {
		beforeList, _ := attStore.ListByReport(ctx, reportID)
		wrapStore.failPut = true
		defer func() { wrapStore.failPut = false }()

		upReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "fail_disk.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, nil)
		upRec := httptest.NewRecorder()
		server.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusInternalServerError {
			t.Fatalf("storage failure status = %d, want 500", upRec.Code)
		}
		afterList, _ := attStore.ListByReport(ctx, reportID)
		if len(afterList) != len(beforeList) {
			t.Fatalf("DB record count changed despite storage failure: before=%d after=%d", len(beforeList), len(afterList))
		}
	})

	// 19. Database failure after file is written -> compensation deletes file (zero orphan files)
	if setForceDBErr != nil {
		t.Run("19_database_failure_after_file_saved_deletes_orphan_file", func(t *testing.T) {
			filesBefore := countFilesInDir(uploadDir)
			setForceDBErr(errors.New("simulated database commit failure"))
			defer setForceDBErr(nil)

			upReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "tx_fail.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, nil)
			upRec := httptest.NewRecorder()
			server.ServeHTTP(upRec, upReq)
			if upRec.Code != http.StatusInternalServerError {
				t.Fatalf("DB failure status = %d, want 500", upRec.Code)
			}
			filesAfter := countFilesInDir(uploadDir)
			if filesAfter != filesBefore {
				t.Fatalf("orphan file remained on disk after DB failure: before=%d after=%d", filesBefore, filesAfter)
			}
		})
	}

	// 20. File metadata does not match actual binary content (declared size mismatch & on-disk tampering)
	t.Run("20_file_metadata_mismatch_with_actual_content_rejected", func(t *testing.T) {
		filesBefore := countFilesInDir(uploadDir)
		// Case A: X-Expected-File-Size declares 999 bytes while actual JPEG is 18 bytes
		mismatchReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "mismatch.jpg", "image/jpeg", validJPEGBytes, rep1Cookie, map[string]string{
			"X-Expected-File-Size": "999",
		})
		mismatchRec := httptest.NewRecorder()
		server.ServeHTTP(mismatchRec, mismatchReq)
		if mismatchRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 INVALID_FILE on metadata size mismatch, got %d (body=%s)", mismatchRec.Code, mismatchRec.Body.String())
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("orphan file left after metadata mismatch: before=%d after=%d", filesBefore, got)
		}

		// Case B: Stored file on disk is tampered so its bytes/SHA-256 no longer match DB metadata
		pngAtt, err := attStore.GetByID(ctx, reportID, pngAttID)
		if err != nil {
			t.Fatalf("GetByID pngAtt: %v", err)
		}
		fullDiskPath := filepath.Join(uploadDir, filepath.FromSlash(pngAtt.StorageKey))
		if err := os.WriteFile(fullDiskPath, []byte("corrupted-non-png-bytes"), 0o640); err != nil {
			t.Fatalf("tamper file: %v", err)
		}
		dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+pngAttID, nil)
		dlReq.AddCookie(adminCookie)
		dlRec := httptest.NewRecorder()
		server.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 INVALID_FILE when stored file does not match metadata, got %d", dlRec.Code)
		}
	})
}

func TestAttachmentUnitSuite(t *testing.T) {
	mem := newMemoryAttachmentStore()
	runAttachmentTestSuite(
		t,
		mem,
		mem,
		func(_ context.Context, reporter1ID, _, assignedTechUserID, unassignedTechUserID string) (string, string) {
			assignedTechID := "tech-assigned-1"
			mem.AddTechnician(assignedTechUserID, assignedTechID, true)
			mem.AddTechnician(unassignedTechUserID, "tech-other-2", true)
			repID := "report-001"
			mem.AddReport(ReportAccessInfo{
				ID:                     repID,
				ReporterID:             reporter1ID,
				AssignedTechnicianID:   &assignedTechID,
				ActiveAssignmentTechID: &assignedTechID,
				Status:                 "ASSIGNED",
			})
			return repID, assignedTechID
		},
		mem.SetForceDBErr,
	)
}

func TestAttachmentPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL attachment integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL attachment test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL attachment test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_att_" + hex.EncodeToString(rnd[:])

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

	authRepo := auth.NewRepository(scopedDB.Pool())
	attRepo := NewRepository(scopedDB)

	runAttachmentTestSuite(
		t,
		authRepo,
		attRepo,
		func(ctx context.Context, reporter1ID, _, assignedTechUserID, unassignedTechUserID string) (string, string) {
			var assignedTechID string
			if err := scopedDB.Pool().QueryRow(ctx, `
				INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
				VALUES ($1, 'Tech Assigned', 'CLASSROOM', true, 'ACTIVE')
				RETURNING id
			`, assignedTechUserID).Scan(&assignedTechID); err != nil {
				t.Fatalf("insert assigned technician: %v", err)
			}
			if _, err := scopedDB.Pool().Exec(ctx, `
				INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
				VALUES ($1, 'Tech Other', 'PUBLIC_INFRASTRUCTURE', true, 'ACTIVE')
			`, unassignedTechUserID); err != nil {
				t.Fatalf("insert unassigned technician: %v", err)
			}

			var repID string
			if err := scopedDB.Pool().QueryRow(ctx, `
				INSERT INTO reports (
					reporter_id, description, location_note,
					location_category, category_source,
					priority_score, priority_source,
					status, assigned_technician_id
				)
				VALUES (
					$1, 'Air menetes dari unit indoor AC di atas meja dosen.', 'Gedung Kuliah Umum Lantai 1 Ruang 101',
					'CLASSROOM', 'AI',
					4, 'AI',
					'ASSIGNED', $2
				)
				RETURNING id
			`, reporter1ID, assignedTechID).Scan(&repID); err != nil {
				t.Fatalf("insert test report: %v", err)
			}
			if _, err := scopedDB.Pool().Exec(ctx, `
				INSERT INTO report_assignments (report_id, technician_id, via)
				VALUES ($1, $2, 'WEB')
			`, repID, assignedTechID); err != nil {
				t.Fatalf("insert active report_assignment: %v", err)
			}
			return repID, assignedTechID
		},
		nil,
	)

	// Scenario 19 on real PostgreSQL: verify DB rollback / constraint failure triggers compensation file deletion
	t.Run("19_postgres_db_failure_triggers_compensation_file_cleanup", func(t *testing.T) {
		uploadDir := t.TempDir()
		localStore, err := storage.NewLocalStorage(uploadDir)
		if err != nil {
			t.Fatalf("NewLocalStorage: %v", err)
		}
		// Wrap Repository with a failing SaveWithLimitTx to simulate a mid-transaction DB failure on real Postgres
		failingRepo := &txFailingRepo{Store: attRepo}
		svc := NewService(failingRepo, localStore, 2048, 3)

		var repID, reporterID string
		if err := scopedDB.Pool().QueryRow(ctx, `SELECT id, reporter_id FROM reports LIMIT 1`).Scan(&repID, &reporterID); err != nil {
			t.Fatalf("lookup report: %v", err)
		}
		caller, err := authRepo.GetUserByID(ctx, reporterID)
		if err != nil {
			t.Fatalf("GetUserByID: %v", err)
		}

		filesBefore := countFilesInDir(uploadDir)
		_, upErr := svc.UploadBefore(ctx, caller, UploadInput{
			ReportID:         repID,
			OriginalFilename: "rollback.jpg",
			Reader:           bytes.NewReader(validJPEGBytes),
		})
		if upErr == nil {
			t.Fatal("expected database transaction error, got nil")
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("expected 0 orphan files on disk after Postgres tx failure, got %d", got)
		}
	})

	// Follow-up Security & Concurrency Regression Suite on real PostgreSQL transactions:
	// - TOCTOU: assignment changes from Tech A to Tech B while Tech A's upload AFTER is in progress
	// - TOCTOU: Tech A is deactivated while Tech A's upload AFTER is in progress
	// - Assignment source-of-truth desync between reports.assigned_technician_id and report_assignments
	// - Two concurrent AFTER uploads racing against maxFiles=1 (and concurrent upload vs reassignment)
	t.Run("21_postgres_toctou_and_concurrency_regression_suite", func(t *testing.T) {
		passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)
		repUser, err := authRepo.CreateUser(ctx, "rep.pg.race@campus.local", string(passHash), "Reporter PG Race", auth.RoleReporter)
		if err != nil {
			t.Fatalf("create repUser: %v", err)
		}
		techAUser, err := authRepo.CreateUser(ctx, "techa.pg.race@campus.local", string(passHash), "Tech A PG Race", auth.RoleTechnician)
		if err != nil {
			t.Fatalf("create techAUser: %v", err)
		}
		techBUser, err := authRepo.CreateUser(ctx, "techb.pg.race@campus.local", string(passHash), "Tech B PG Race", auth.RoleTechnician)
		if err != nil {
			t.Fatalf("create techBUser: %v", err)
		}

		var techAID, techBID string
		if err := scopedDB.Pool().QueryRow(ctx, `
			INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
			VALUES ($1, 'Tech A PG', 'CLASSROOM', true, 'ACTIVE')
			RETURNING id
		`, techAUser.ID).Scan(&techAID); err != nil {
			t.Fatalf("insert techA: %v", err)
		}
		if err := scopedDB.Pool().QueryRow(ctx, `
			INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
			VALUES ($1, 'Tech B PG', 'CLASSROOM', true, 'ACTIVE')
			RETURNING id
		`, techBUser.ID).Scan(&techBID); err != nil {
			t.Fatalf("insert techB: %v", err)
		}

		var raceReportID string
		if err := scopedDB.Pool().QueryRow(ctx, `
			INSERT INTO reports (
				reporter_id, description, location_note,
				location_category, category_source, priority_score, priority_source,
				status, assigned_technician_id
			)
			VALUES (
				$1, 'Lampu kelas berkedip dan mati saat kuliah berlangsung.', 'Gedung B Ruang 301',
				'CLASSROOM', 'AI', 3, 'AI', 'ASSIGNED', $2
			)
			RETURNING id
		`, repUser.ID, techAID).Scan(&raceReportID); err != nil {
			t.Fatalf("insert raceReport: %v", err)
		}

		resetAssignmentToTechA := func() {
			_, _ = scopedDB.Pool().Exec(ctx, `DELETE FROM report_attachments WHERE report_id = $1`, raceReportID)
			_, _ = scopedDB.Pool().Exec(ctx, `DELETE FROM report_assignments WHERE report_id = $1`, raceReportID)
			if _, err := scopedDB.Pool().Exec(ctx, `
				UPDATE technicians SET is_active = true, onboarding_status = 'ACTIVE' WHERE id IN ($1, $2)
			`, techAID, techBID); err != nil {
				t.Fatalf("reset technicians active: %v", err)
			}
			if _, err := scopedDB.Pool().Exec(ctx, `
				UPDATE reports SET status = 'ASSIGNED', assigned_technician_id = $2 WHERE id = $1
			`, raceReportID, techAID); err != nil {
				t.Fatalf("reset report assignee: %v", err)
			}
			if _, err := scopedDB.Pool().Exec(ctx, `
				INSERT INTO report_assignments (report_id, technician_id, via)
				VALUES ($1, $2, 'WEB')
			`, raceReportID, techAID); err != nil {
				t.Fatalf("reset report_assignments: %v", err)
			}
		}

		// Sub-case A: Assignment changes from Tech A to Tech B while Tech A's upload AFTER is mid-flight
		t.Run("assignment_changes_to_tech_b_mid_upload_rejected_and_compensated", func(t *testing.T) {
			resetAssignmentToTechA()
			uploadDir := t.TempDir()
			localStore, _ := storage.NewLocalStorage(uploadDir)
			hooked := &hookStorage{Storage: localStore}
			svc := NewService(attRepo, hooked, 2048, 3)

			hooked.afterPut = func(_ string) {
				// Reassign report from Tech A to Tech B in PostgreSQL AFTER Tech A passed service pre-check
				// and wrote the file to disk, right before SaveWithLimitTx runs.
				_, err := scopedDB.Pool().Exec(ctx, `
					UPDATE report_assignments
					   SET released_at = now(), release_reason = 'reassigned to tech B'
					 WHERE report_id = $1 AND released_at IS NULL
				`, raceReportID)
				if err != nil {
					t.Errorf("release assignment: %v", err)
				}
				_, err = scopedDB.Pool().Exec(ctx, `
					INSERT INTO report_assignments (report_id, technician_id, via)
					VALUES ($1, $2, 'ADMIN')
				`, raceReportID, techBID)
				if err != nil {
					t.Errorf("insert new assignment: %v", err)
				}
				_, err = scopedDB.Pool().Exec(ctx, `
					UPDATE reports SET assigned_technician_id = $2 WHERE id = $1
				`, raceReportID, techBID)
				if err != nil {
					t.Errorf("update report assignee: %v", err)
				}
			}

			filesBefore := countFilesInDir(uploadDir)
			_, upErr := svc.UploadAfter(ctx, techAUser, UploadInput{
				ReportID:         raceReportID,
				OriginalFilename: "stale_tech_a.jpg",
				Reader:           bytes.NewReader(validJPEGBytes),
			})
			if !errors.Is(upErr, ErrForbiddenReportAccess) {
				t.Fatalf("expected ErrForbiddenReportAccess on mid-upload reassignment, got %v", upErr)
			}
			if got := countFilesInDir(uploadDir); got != filesBefore {
				t.Fatalf("expected 0 orphan files on disk after mid-upload reassignment, got %d", got)
			}
			var dbCount int
			_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM report_attachments WHERE report_id = $1`, raceReportID).Scan(&dbCount)
			if dbCount != 0 {
				t.Fatalf("expected 0 DB attachment rows for unauthorized upload, got %d", dbCount)
			}
		})

		// Sub-case B: Tech A is deactivated in PostgreSQL while upload AFTER is mid-flight
		t.Run("technician_deactivated_mid_upload_rejected_and_compensated", func(t *testing.T) {
			resetAssignmentToTechA()
			uploadDir := t.TempDir()
			localStore, _ := storage.NewLocalStorage(uploadDir)
			hooked := &hookStorage{Storage: localStore}
			svc := NewService(attRepo, hooked, 2048, 3)

			hooked.afterPut = func(_ string) {
				_, err := scopedDB.Pool().Exec(ctx, `
					UPDATE technicians SET is_active = false, onboarding_status = 'DISABLED' WHERE id = $1
				`, techAID)
				if err != nil {
					t.Errorf("deactivate techA: %v", err)
				}
			}

			filesBefore := countFilesInDir(uploadDir)
			_, upErr := svc.UploadAfter(ctx, techAUser, UploadInput{
				ReportID:         raceReportID,
				OriginalFilename: "deactivated_mid_upload.jpg",
				Reader:           bytes.NewReader(validJPEGBytes),
			})
			if !errors.Is(upErr, ErrForbiddenReportAccess) {
				t.Fatalf("expected ErrForbiddenReportAccess when technician deactivated mid-upload, got %v", upErr)
			}
			if got := countFilesInDir(uploadDir); got != filesBefore {
				t.Fatalf("expected 0 orphan files on disk after mid-upload deactivation, got %d", got)
			}
		})

		// Sub-case C: Desynchronized state between reports.assigned_technician_id and report_assignments
		t.Run("inconsistent_report_and_report_assignments_rejected_in_postgres", func(t *testing.T) {
			resetAssignmentToTechA()
			uploadDir := t.TempDir()
			localStore, _ := storage.NewLocalStorage(uploadDir)
			svc := NewService(attRepo, localStore, 2048, 3)

			// Release the active row in report_assignments while leaving reports.assigned_technician_id = techAID
			_, err := scopedDB.Pool().Exec(ctx, `
				UPDATE report_assignments SET released_at = now(), release_reason = 'desync test'
				 WHERE report_id = $1 AND released_at IS NULL
			`, raceReportID)
			if err != nil {
				t.Fatalf("release report_assignments: %v", err)
			}

			filesBefore := countFilesInDir(uploadDir)
			_, upErr := svc.UploadAfter(ctx, techAUser, UploadInput{
				ReportID:         raceReportID,
				OriginalFilename: "desync_pg.jpg",
				Reader:           bytes.NewReader(validJPEGBytes),
			})
			if !errors.Is(upErr, ErrForbiddenReportAccess) {
				t.Fatalf("expected ErrForbiddenReportAccess when report_assignments has no active row, got %v", upErr)
			}
			if got := countFilesInDir(uploadDir); got != filesBefore {
				t.Fatalf("expected 0 orphan files, got %d", got)
			}
		})

		// Sub-case D: Concurrent AFTER uploads from multiple goroutines racing against maxFiles=1
		t.Run("concurrent_after_uploads_enforce_max_files_and_clean_up_loser_file", func(t *testing.T) {
			resetAssignmentToTechA()
			uploadDir := t.TempDir()
			localStore, _ := storage.NewLocalStorage(uploadDir)

			const workers = 4
			readyCh := make(chan struct{})
			var barrierWG sync.WaitGroup
			barrierWG.Add(workers)

			barrierStore := &hookStorage{
				Storage: localStore,
				afterPut: func(_ string) {
					barrierWG.Done()
					<-readyCh
				},
			}
			// Set maxFiles = 1 so all 4 concurrent goroutines pass the initial pre-check (count=0),
			// write their files, and then contend on SaveWithLimitTx (FOR UPDATE lock on reports).
			svc := NewService(attRepo, barrierStore, 2048, 1)

			go func() {
				barrierWG.Wait()
				close(readyCh)
			}()

			errs := make([]error, workers)
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					_, errs[idx] = svc.UploadAfter(ctx, techAUser, UploadInput{
						ReportID:         raceReportID,
						OriginalFilename: fmt.Sprintf("concurrent_%d.jpg", idx),
						Reader:           bytes.NewReader(validJPEGBytes),
					})
				}(i)
			}
			wg.Wait()

			successCount := 0
			tooManyCount := 0
			for _, e := range errs {
				if e == nil {
					successCount++
				} else if errors.Is(e, ErrTooManyAttachments) {
					tooManyCount++
				} else {
					t.Fatalf("unexpected error in concurrent upload: %v", e)
				}
			}
			if successCount != 1 || tooManyCount != workers-1 {
				t.Fatalf("expected 1 success and %d ErrTooManyAttachments, got success=%d tooMany=%d", workers-1, successCount, tooManyCount)
			}
			if got := countFilesInDir(uploadDir); got != 1 {
				t.Fatalf("expected exactly 1 file on disk (losers compensated), got %d", got)
			}
		})
	})
}

type txFailingRepo struct {
	Store
}

func (f *txFailingRepo) SaveWithLimitTx(_ context.Context, _ int, _ CreateRecord) (Attachment, error) {
	return Attachment{}, errors.New("simulated PostgreSQL transaction commit failure")
}

// hookStorage triggers an external callback right after Put succeeds (after pre-checks pass
// and the file has been written to disk, but before SaveWithLimitTx executes).
type hookStorage struct {
	storage.Storage
	afterPut func(key string)
}

func (h *hookStorage) Put(ctx context.Context, key string, r io.Reader) error {
	if err := h.Storage.Put(ctx, key, r); err != nil {
		return err
	}
	if h.afterPut != nil {
		h.afterPut(key)
	}
	return nil
}

func TestAttachmentTOCTOUAndAssignmentSourceOfTruthUnit(t *testing.T) {
	ctx := context.Background()
	mem := newMemoryAttachmentStore()
	uploadDir := t.TempDir()
	localStore, err := storage.NewLocalStorage(uploadDir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}
	hookedStore := &hookStorage{Storage: localStore}
	svc := NewService(mem, hookedStore, 2048, 2)

	passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)
	repUser, _ := mem.CreateUser(ctx, "rep.toctou@campus.local", string(passHash), "Reporter", auth.RoleReporter)
	techAUser, _ := mem.CreateUser(ctx, "techa.toctou@campus.local", string(passHash), "Tech A", auth.RoleTechnician)
	techBUser, _ := mem.CreateUser(ctx, "techb.toctou@campus.local", string(passHash), "Tech B", auth.RoleTechnician)

	techAID := "tech-a"
	techBID := "tech-b"
	mem.AddTechnician(techAUser.ID, techAID, true)
	mem.AddTechnician(techBUser.ID, techBID, true)

	reportID := "rep-toctou-1"
	resetReport := func() {
		mem.AddTechnician(techAUser.ID, techAID, true)
		mem.AddTechnician(techBUser.ID, techBID, true)
		mem.AddReport(ReportAccessInfo{
			ID:                     reportID,
			ReporterID:             repUser.ID,
			AssignedTechnicianID:   &techAID,
			ActiveAssignmentTechID: &techAID,
			Status:                 "ASSIGNED",
		})
	}

	// 1. TOCTOU: Technician A starts upload AFTER, assignment changes to Technician B right after file is written
	t.Run("toctou_assignment_changes_to_tech_b_during_upload_after", func(t *testing.T) {
		resetReport()
		filesBefore := countFilesInDir(uploadDir)

		hookedStore.afterPut = func(_ string) {
			// Mid-flight reassignment from Tech A to Tech B after pre-check and file write
			mem.AddReport(ReportAccessInfo{
				ID:                     reportID,
				ReporterID:             repUser.ID,
				AssignedTechnicianID:   &techBID,
				ActiveAssignmentTechID: &techBID,
				Status:                 "ASSIGNED",
			})
		}
		defer func() { hookedStore.afterPut = nil }()

		_, err := svc.UploadAfter(ctx, techAUser, UploadInput{
			ReportID:         reportID,
			OriginalFilename: "after_race.jpg",
			Reader:           bytes.NewReader(validJPEGBytes),
		})
		if !errors.Is(err, ErrForbiddenReportAccess) {
			t.Fatalf("expected ErrForbiddenReportAccess when assignment changed mid-upload, got %v", err)
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("orphan file left on disk after TOCTOU reassignment rejection: before=%d after=%d", filesBefore, got)
		}
		list, _ := mem.ListByReport(ctx, reportID)
		if len(list) != 0 {
			t.Fatalf("expected 0 saved AFTER attachments, got %d", len(list))
		}
	})

	// 2. TOCTOU: Technician A is deactivated while upload AFTER is in progress
	t.Run("toctou_technician_deactivated_during_upload_after", func(t *testing.T) {
		resetReport()
		filesBefore := countFilesInDir(uploadDir)

		hookedStore.afterPut = func(_ string) {
			mem.AddTechnician(techAUser.ID, techAID, false)
		}
		defer func() { hookedStore.afterPut = nil }()

		_, err := svc.UploadAfter(ctx, techAUser, UploadInput{
			ReportID:         reportID,
			OriginalFilename: "after_deactivated.jpg",
			Reader:           bytes.NewReader(validJPEGBytes),
		})
		if !errors.Is(err, ErrForbiddenReportAccess) {
			t.Fatalf("expected ErrForbiddenReportAccess when technician deactivated mid-upload, got %v", err)
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("orphan file left on disk after TOCTOU deactivation rejection: before=%d after=%d", filesBefore, got)
		}
	})

	// 3. Inconsistent assignment between reports.assigned_technician_id and report_assignments
	t.Run("inconsistent_assignment_between_reports_and_report_assignments_rejected", func(t *testing.T) {
		resetReport()
		filesBefore := countFilesInDir(uploadDir)

		// Case A: reports.assigned_technician_id = Tech A, but active report_assignments = Tech B
		mem.AddReport(ReportAccessInfo{
			ID:                     reportID,
			ReporterID:             repUser.ID,
			AssignedTechnicianID:   &techAID,
			ActiveAssignmentTechID: &techBID,
			Status:                 "ASSIGNED",
		})
		_, err := svc.UploadAfter(ctx, techAUser, UploadInput{
			ReportID:         reportID,
			OriginalFilename: "desync1.jpg",
			Reader:           bytes.NewReader(validJPEGBytes),
		})
		if !errors.Is(err, ErrForbiddenReportAccess) {
			t.Fatalf("expected ErrForbiddenReportAccess when report_assignments mismatches reports, got %v", err)
		}

		// Case B: reports.assigned_technician_id = Tech A, but no active row in report_assignments (nil)
		mem.AddReport(ReportAccessInfo{
			ID:                     reportID,
			ReporterID:             repUser.ID,
			AssignedTechnicianID:   &techAID,
			ActiveAssignmentTechID: nil,
			Status:                 "ASSIGNED",
		})
		_, err = svc.UploadAfter(ctx, techAUser, UploadInput{
			ReportID:         reportID,
			OriginalFilename: "desync2.jpg",
			Reader:           bytes.NewReader(validJPEGBytes),
		})
		if !errors.Is(err, ErrForbiddenReportAccess) {
			t.Fatalf("expected ErrForbiddenReportAccess when active report_assignments row is missing, got %v", err)
		}
		if got := countFilesInDir(uploadDir); got != filesBefore {
			t.Fatalf("expected 0 orphan files, got %d", got)
		}
	})
}

var (
	validMP4Bytes = []byte{
		0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm',
		0x00, 0x00, 0x02, 0x00, 'i', 's', 'o', 'm', 'm', 'p', '4', '2',
		0x00, 0x00, 0x00, 0x10, 'm', 'd', 'a', 't', 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
	}
	validWebMBytes = []byte{
		0x1A, 0x45, 0xDF, 0xA3, 0x93,
		0x42, 0x86, 0x81, 0x01,
		0x42, 0xF7, 0x81, 0x01,
		0x42, 0xF2, 0x81, 0x04,
		0x42, 0x82, 0x84, 'w', 'e', 'b', 'm',
		0x18, 0x53, 0x80, 0x67, 0x84, 0xEC, 0x82, 0x00, 0x00,
	}
	invalidMOVBytes = []byte{
		0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'q', 't', ' ', ' ',
		0x00, 0x00, 0x02, 0x00, 'q', 't', ' ', ' ', 'i', 's', 'o', 'm',
	}
	invalidMKVBytes = []byte{
		0x1A, 0x45, 0xDF, 0xA3, 0x8B,
		0x42, 0x82, 0x88, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a',
	}
	invalidHEICBytes = []byte{
		0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c',
		0x00, 0x00, 0x00, 0x00, 'm', 'i', 'f', '1', 'i', 's', 'o', 'm',
	}
)

func TestEvidenceVideoAndLastEvidenceGuard(t *testing.T) {
	t.Run("magic_bytes_detects_mp4_and_webm_and_rejects_mov_mkv_heic", func(t *testing.T) {
		mimeMP4, extMP4, err := DetectMediaMimeType(validMP4Bytes)
		if err != nil || mimeMP4 != MimeMP4 || extMP4 != ".mp4" {
			t.Fatalf("DetectMediaMimeType(MP4) = (%q, %q, %v), want (video/mp4, .mp4, nil)", mimeMP4, extMP4, err)
		}
		mimeWebM, extWebM, err := DetectMediaMimeType(validWebMBytes)
		if err != nil || mimeWebM != MimeWebM || extWebM != ".webm" {
			t.Fatalf("DetectMediaMimeType(WebM) = (%q, %q, %v), want (video/webm, .webm, nil)", mimeWebM, extWebM, err)
		}
		for name, sample := range map[string][]byte{
			"quicktime_mov": invalidMOVBytes,
			"matroska_mkv":  invalidMKVBytes,
			"heic_image":    invalidHEICBytes,
			"fake_mp4_text": []byte("not-a-real-mp4-video"),
		} {
			if gotMime, _, err := DetectMediaMimeType(sample); !errors.Is(err, ErrUnsupportedFileType) {
				t.Fatalf("%s should fail with ErrUnsupportedFileType, got mime=%q err=%v", name, gotMime, err)
			}
		}
	})

	t.Run("per_type_limits_range_playback_after_photo_only_and_last_evidence_guard", func(t *testing.T) {
		ctx := context.Background()
		mem := newMemoryAttachmentStore()
		uploadDir := t.TempDir()
		localStore, err := storage.NewLocalStorage(uploadDir)
		if err != nil {
			t.Fatalf("NewLocalStorage: %v", err)
		}

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		authSvc := auth.NewService(mem, clock.RealClock{}, 2*time.Hour)
		// Image limit = 1024 B, Video limit = 4096 B, maxFiles = 5
		attSvc := NewService(mem, localStore, 1024, 5).WithVideoMaxBytes(4096)
		attHandler := NewHandler(attSvc, authSvc, logger)

		mux := http.NewServeMux()
		attHandler.RegisterRoutes(mux)
		server := httpx.StandardMiddleware(logger, auth.ValidateCSRFOrigin([]string{"http://localhost:3000"}, mux))

		passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)
		repUser, _ := mem.CreateUser(ctx, "rep.vid@campus.local", string(passHash), "Pelapor Video", auth.RoleReporter)
		otherRep, _ := mem.CreateUser(ctx, "rep.other@campus.local", string(passHash), "Pelapor Lain", auth.RoleReporter)
		techUser, _ := mem.CreateUser(ctx, "tech.vid@campus.local", string(passHash), "Teknisi", auth.RoleTechnician)
		adminUser, _ := mem.CreateUser(ctx, "adm.vid@campus.local", string(passHash), "Admin", auth.RoleAdmin)

		techID := "tech-vid-1"
		mem.AddTechnician(techUser.ID, techID, true)
		reportID := "rep-video-evidence-1"
		mem.AddReport(ReportAccessInfo{
			ID:                     reportID,
			ReporterID:             repUser.ID,
			AssignedTechnicianID:   &techID,
			ActiveAssignmentTechID: &techID,
			Status:                 "IN_PROGRESS",
		})

		login := func(email string) *http.Cookie {
			tok, _, _, lErr := authSvc.Login(ctx, email, "StrongPass#2026!", "test", "127.0.0.1")
			if lErr != nil {
				t.Fatalf("login(%s): %v", email, lErr)
			}
			return &http.Cookie{Name: auth.SessionCookieName, Value: tok}
		}
		repCookie := login(repUser.Email)
		otherCookie := login(otherRep.Email)
		techCookie := login(techUser.Email)
		adminCookie := login(adminUser.Email)

		// 1. Photo exceeding imageMaxBytes (1500 B > 1024 B) MUST be rejected even though <= videoMaxBytes (4096 B)
		oversizedPhoto := append([]byte{}, validJPEGBytes...)
		oversizedPhoto = append(oversizedPhoto, bytes.Repeat([]byte{0x00}, 1500)...)
		photoTooBigReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "big.jpg", "image/jpeg", oversizedPhoto, repCookie, nil)
		photoTooBigRec := httptest.NewRecorder()
		server.ServeHTTP(photoTooBigRec, photoTooBigReq)
		if photoTooBigRec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized photo status = %d, want 413 (body=%s)", photoTooBigRec.Code, photoTooBigRec.Body.String())
		}
		if got := countFilesInDir(uploadDir); got != 0 {
			t.Fatalf("expected 0 orphan files after oversized photo, got %d", got)
		}

		// 2. Video (2048 B > imageMaxBytes 1024 B, <= videoMaxBytes 4096 B) succeeds on field "videos"
		mediumMP4 := append([]byte{}, validMP4Bytes...)
		mediumMP4 = append(mediumMP4, bytes.Repeat([]byte{0xAA}, 2000)...)
		var mp4Body bytes.Buffer
		mw := multipart.NewWriter(&mp4Body)
		partHdr := make(textproto.MIMEHeader)
		partHdr.Set("Content-Disposition", `form-data; name="videos"; filename="bocor.mp4"`)
		partHdr.Set("Content-Type", "video/mp4")
		p, _ := mw.CreatePart(partHdr)
		_, _ = p.Write(mediumMP4)
		_ = mw.Close()

		vidReq := httptest.NewRequest(http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", &mp4Body)
		vidReq.Header.Set("Content-Type", mw.FormDataContentType())
		vidReq.Header.Set("Origin", "http://localhost:3000")
		vidReq.AddCookie(repCookie)
		vidRec := httptest.NewRecorder()
		server.ServeHTTP(vidRec, vidReq)
		if vidRec.Code != http.StatusCreated {
			t.Fatalf("valid MP4 upload status = %d, want 201 (body=%s)", vidRec.Code, vidRec.Body.String())
		}
		var vidResp struct {
			Data Attachment `json:"data"`
		}
		_ = json.Unmarshal(vidRec.Body.Bytes(), &vidResp)
		if vidResp.Data.MimeType != MimeMP4 {
			t.Fatalf("mime = %q, want video/mp4", vidResp.Data.MimeType)
		}
		mp4AttID := vidResp.Data.ID

		// 3. Video exceeding videoMaxBytes (5000 B > 4096 B) rejected with 413 and leaves no orphan file
		filesBeforeBigVid := countFilesInDir(uploadDir)
		hugeWebM := append([]byte{}, validWebMBytes...)
		hugeWebM = append(hugeWebM, bytes.Repeat([]byte{0xBB}, 5000)...)
		bigVidReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "huge.webm", "video/webm", hugeWebM, repCookie, nil)
		bigVidRec := httptest.NewRecorder()
		server.ServeHTTP(bigVidRec, bigVidReq)
		if bigVidRec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized video status = %d, want 413 (body=%s)", bigVidRec.Code, bigVidRec.Body.String())
		}
		if got := countFilesInDir(uploadDir); got != filesBeforeBigVid {
			t.Fatalf("orphan file left after oversized video: before=%d after=%d", filesBeforeBigVid, got)
		}

		// 4. Technician AFTER upload rejects video (photo-only rule)
		afterVidReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/after", "after.mp4", "video/mp4", validMP4Bytes, techCookie, nil)
		afterVidRec := httptest.NewRecorder()
		server.ServeHTTP(afterVidRec, afterVidReq)
		if afterVidRec.Code != http.StatusBadRequest {
			t.Fatalf("AFTER video upload status = %d, want 400 (body=%s)", afterVidRec.Code, afterVidRec.Body.String())
		}

		// 5. Other reporter cannot download video attachment -> 403 FORBIDDEN
		forbidReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+mp4AttID, nil)
		forbidReq.AddCookie(otherCookie)
		forbidRec := httptest.NewRecorder()
		server.ServeHTTP(forbidRec, forbidReq)
		if forbidRec.Code != http.StatusForbidden {
			t.Fatalf("other reporter video download status = %d, want 403", forbidRec.Code)
		}

		// 6. Admin streams video with HTTP Range request -> 206 Partial Content
		rangeReq := httptest.NewRequest(http.MethodGet, "/api/v1/reports/"+reportID+"/attachments/"+mp4AttID, nil)
		rangeReq.Header.Set("Range", "bytes=0-11")
		rangeReq.AddCookie(adminCookie)
		rangeRec := httptest.NewRecorder()
		server.ServeHTTP(rangeRec, rangeReq)
		if rangeRec.Code != http.StatusPartialContent {
			t.Fatalf("Range GET video status = %d, want 206", rangeRec.Code)
		}
		if !bytes.Equal(rangeRec.Body.Bytes(), mediumMP4[:12]) {
			t.Fatalf("Range bytes mismatch: got %x, want %x", rangeRec.Body.Bytes(), mediumMP4[:12])
		}

		// 7. Reporter cannot delete the last remaining BEFORE evidence -> 409 LAST_EVIDENCE
		delLastReq := httptest.NewRequest(http.MethodDelete, "/api/v1/reports/"+reportID+"/attachments/"+mp4AttID, nil)
		delLastReq.Header.Set("Origin", "http://localhost:3000")
		delLastReq.AddCookie(repCookie)
		delLastRec := httptest.NewRecorder()
		server.ServeHTTP(delLastRec, delLastReq)
		if delLastRec.Code != http.StatusConflict {
			t.Fatalf("deleting last BEFORE evidence status = %d, want 409 (body=%s)", delLastRec.Code, delLastRec.Body.String())
		}

		// 8. Adding a WebM video allows deleting the first MP4 while keeping >= 1 BEFORE evidence
		webmReq := buildMultipartRequest(t, http.MethodPost, "/api/v1/reports/"+reportID+"/attachments/before", "rekaman.webm", "video/webm", validWebMBytes, repCookie, nil)
		webmRec := httptest.NewRecorder()
		server.ServeHTTP(webmRec, webmReq)
		if webmRec.Code != http.StatusCreated {
			t.Fatalf("WebM upload status = %d, want 201", webmRec.Code)
		}

		delFirstReq := httptest.NewRequest(http.MethodDelete, "/api/v1/reports/"+reportID+"/attachments/"+mp4AttID, nil)
		delFirstReq.Header.Set("Origin", "http://localhost:3000")
		delFirstReq.AddCookie(repCookie)
		delFirstRec := httptest.NewRecorder()
		server.ServeHTTP(delFirstRec, delFirstReq)
		if delFirstRec.Code != http.StatusOK {
			t.Fatalf("deleting 1 of 2 BEFORE evidences status = %d, want 200", delFirstRec.Code)
		}
	})
}
