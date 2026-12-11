package technician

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
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/migrations"
)

// memoryTechStore implements Store and auth.Store in memory for unit & error-injection tests.
type memoryTechStore struct {
	mu       sync.Mutex
	users    map[string]auth.User // by id
	byEmail  map[string]string    // lower(email) -> id
	sessions map[string]auth.Session
	techs    map[string]Technician // by tech id
	byUser   map[string]string     // user_id -> tech id
	forceErr error

	linkCodes map[string]memLinkCode // hex(sha256) -> code
	groups    map[int64]TelegramGroup
}

func newMemoryTechStore() *memoryTechStore {
	return &memoryTechStore{
		users:    make(map[string]auth.User),
		byEmail:  make(map[string]string),
		sessions: make(map[string]auth.Session),
		techs:    make(map[string]Technician),
		byUser:   make(map[string]string),
	}
}

func (m *memoryTechStore) SetForceErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forceErr = err
}

func (m *memoryTechStore) CreateUser(_ context.Context, email, passwordHash, fullName, role string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	norm := strings.ToLower(strings.TrimSpace(email))
	if _, exists := m.byEmail[norm]; exists {
		return auth.User{}, auth.ErrEmailTaken
	}
	now := time.Now().UTC()
	u := auth.User{
		ID:           fmt.Sprintf("u-%d", len(m.users)+1),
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

func (m *memoryTechStore) SeedAdminIdempotent(ctx context.Context, email, passwordHash, fullName string) (bool, auth.User, error) {
	u, err := m.CreateUser(ctx, email, passwordHash, fullName, auth.RoleAdmin)
	if err != nil {
		return false, auth.User{}, err
	}
	return true, u, nil
}

func (m *memoryTechStore) GetUserByEmail(_ context.Context, email string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return auth.User{}, auth.ErrInvalidCredentials
	}
	return m.users[id], nil
}

func (m *memoryTechStore) GetUserByID(_ context.Context, id string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return auth.User{}, auth.ErrSessionNotFound
	}
	return u, nil
}

func (m *memoryTechStore) CreateSession(_ context.Context, s auth.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[hex.EncodeToString(s.TokenHash)] = s
	return nil
}

func (m *memoryTechStore) GetSessionWithUser(_ context.Context, tokenHash []byte) (auth.Session, auth.User, error) {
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

func (m *memoryTechStore) DeleteSession(_ context.Context, tokenHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hex.EncodeToString(tokenHash))
	return nil
}

func (m *memoryTechStore) Create(_ context.Context, in CreateRecord) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Technician{}, m.forceErr
	}
	var email string
	if in.Email != "" && in.PasswordHash != "" && (in.UserID == nil || *in.UserID == "") {
		norm := strings.ToLower(strings.TrimSpace(in.Email))
		if _, exists := m.byEmail[norm]; exists {
			return Technician{}, auth.ErrEmailTaken
		}
		now := time.Now().UTC()
		u := auth.User{
			ID:           fmt.Sprintf("u-%d", len(m.users)+1),
			Email:        norm,
			PasswordHash: in.PasswordHash,
			FullName:     in.FullName,
			Role:         auth.RoleTechnician,
			IsActive:     in.IsActive,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		m.users[u.ID] = u
		m.byEmail[norm] = u.ID
		uid := u.ID
		in.UserID = &uid
		email = u.Email
	} else if in.UserID != nil && *in.UserID != "" {
		u, ok := m.users[*in.UserID]
		if !ok {
			return Technician{}, ErrUserNotFound
		}
		if u.Role != auth.RoleTechnician {
			return Technician{}, ErrInvalidUserRoleForTechnician
		}
		if _, exists := m.byUser[*in.UserID]; exists {
			return Technician{}, ErrTechnicianAlreadyExists
		}
		email = u.Email
	}
	now := time.Now().UTC()
	status := OnboardingPendingLink
	if !in.IsActive {
		status = OnboardingDisabled
	} else if in.UserID != nil && *in.UserID != "" {
		status = OnboardingActive
	}
	t := Technician{
		ID:               fmt.Sprintf("tech-%d", len(m.techs)+1),
		UserID:           in.UserID,
		Email:            email,
		FullName:         in.FullName,
		Specialization:   in.Specialization,
		IsActive:         in.IsActive,
		OnboardingStatus: status,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	m.techs[t.ID] = t
	if in.UserID != nil && *in.UserID != "" {
		m.byUser[*in.UserID] = t.ID
	}
	return t, nil
}

func (m *memoryTechStore) GetByID(_ context.Context, id string) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Technician{}, m.forceErr
	}
	t, ok := m.techs[id]
	if !ok {
		return Technician{}, ErrTechnicianNotFound
	}
	return t, nil
}

func (m *memoryTechStore) GetByUserID(_ context.Context, userID string) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Technician{}, m.forceErr
	}
	tid, ok := m.byUser[userID]
	if !ok {
		return Technician{}, ErrTechnicianNotFound
	}
	return m.techs[tid], nil
}

func (m *memoryTechStore) UpdateProfileName(_ context.Context, id string, fullName string) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Technician{}, m.forceErr
	}
	t, ok := m.techs[id]
	if !ok {
		return Technician{}, ErrTechnicianNotFound
	}
	t.FullName = fullName
	t.UpdatedAt = time.Now().UTC()
	m.techs[id] = t
	return t, nil
}

func (m *memoryTechStore) SetActiveStatus(_ context.Context, id string, isActive bool) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Technician{}, m.forceErr
	}
	t, ok := m.techs[id]
	if !ok {
		return Technician{}, ErrTechnicianNotFound
	}
	t.IsActive = isActive
	if isActive {
		t.OnboardingStatus = OnboardingActive
	} else {
		t.OnboardingStatus = OnboardingDisabled
	}
	t.UpdatedAt = time.Now().UTC()
	m.techs[id] = t
	return t, nil
}

func (m *memoryTechStore) UpdateAdminFields(_ context.Context, id string, fullName string, specialization string, isActive bool) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Technician{}, m.forceErr
	}
	t, ok := m.techs[id]
	if !ok {
		return Technician{}, ErrTechnicianNotFound
	}
	t.FullName = fullName
	t.Specialization = specialization
	t.IsActive = isActive
	if isActive {
		t.OnboardingStatus = OnboardingActive
	} else {
		t.OnboardingStatus = OnboardingDisabled
	}
	t.UpdatedAt = time.Now().UTC()
	m.techs[id] = t
	return t, nil
}

func (m *memoryTechStore) List(_ context.Context, filter ListFilter) ([]Technician, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return nil, 0, m.forceErr
	}
	var all []Technician
	for _, t := range m.techs {
		if filter.Specialization != "" && t.Specialization != filter.Specialization {
			continue
		}
		if filter.IsActive != nil && t.IsActive != *filter.IsActive {
			continue
		}
		all = append(all, t)
	}
	total := len(all)
	offset := (filter.Page - 1) * filter.PageSize
	if offset >= total {
		return []Technician{}, total, nil
	}
	end := offset + filter.PageSize
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
}

func (m *memoryTechStore) ListActiveBySpecialization(_ context.Context, specialization string) ([]Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return nil, m.forceErr
	}
	var out []Technician
	for _, t := range m.techs {
		if t.IsActive && t.Specialization == specialization {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *memoryTechStore) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return m.forceErr
	}
	t, ok := m.techs[id]
	if !ok {
		return ErrTechnicianNotFound
	}
	delete(m.techs, id)
	if t.UserID != nil && *t.UserID != "" {
		delete(m.byUser, *t.UserID)
	}
	return nil
}

func (m *memoryTechStore) GetByTelegramUserID(_ context.Context, telegramUserID int64) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.techs {
		if t.TelegramUserID != nil && *t.TelegramUserID == telegramUserID {
			return t, nil
		}
	}
	return Technician{}, ErrTechnicianNotFound
}

func (m *memoryTechStore) SaveLinkCode(_ context.Context, id string, codeHash []byte, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.techs[id]
	if !ok {
		return ErrTechnicianNotFound
	}
	if m.linkCodes == nil {
		m.linkCodes = make(map[string]memLinkCode)
	}
	m.linkCodes[hex.EncodeToString(codeHash)] = memLinkCode{techID: id, expiresAt: expiresAt}
	t.HasActiveLinkCode = true
	t.LinkCodeExpiresAt = &expiresAt
	m.techs[id] = t
	return nil
}

func (m *memoryTechStore) RedeemLinkCode(_ context.Context, in RedeemLinkCodeInput) (Technician, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := hex.EncodeToString(in.CodeHash)
	lc, ok := m.linkCodes[key]
	if !ok || !lc.expiresAt.After(in.Now) {
		return Technician{}, ErrInvalidLinkCode
	}
	t := m.techs[lc.techID]
	if !t.IsActive {
		return Technician{}, ErrInvalidLinkCode
	}
	for id, other := range m.techs {
		if id != t.ID && other.TelegramUserID != nil && *other.TelegramUserID == in.TelegramUserID {
			return Technician{}, ErrTelegramAlreadyLinked
		}
	}
	delete(m.linkCodes, key)
	tgID, chatID := in.TelegramUserID, in.TelegramPrivateChatID
	t.TelegramUserID = &tgID
	t.TelegramPrivateChatID = &chatID
	t.TelegramUsername = in.TelegramUsername
	t.OnboardingStatus = OnboardingActive
	t.HasActiveLinkCode = false
	t.LinkCodeExpiresAt = nil
	m.techs[t.ID] = t
	return t, nil
}

func (m *memoryTechStore) SetPendingAfterReport(_ context.Context, technicianID string, reportID *string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.techs[technicianID]
	if !ok {
		return ErrTechnicianNotFound
	}
	t.PendingAfterReportID = reportID
	m.techs[technicianID] = t
	return nil
}

func (m *memoryTechStore) ListTelegramGroups(_ context.Context) ([]TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TelegramGroup, 0, len(m.groups))
	for _, g := range m.groups {
		out = append(out, g)
	}
	return out, nil
}

func (m *memoryTechStore) GetTelegramGroupByID(_ context.Context, id string) (TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.groups {
		if g.ID == id {
			return g, nil
		}
	}
	return TelegramGroup{}, ErrTelegramGroupNotFound
}

func (m *memoryTechStore) GetTelegramGroupByChatID(_ context.Context, chatID int64) (TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g, ok := m.groups[chatID]; ok {
		return g, nil
	}
	return TelegramGroup{}, ErrTelegramGroupNotFound
}

func (m *memoryTechStore) GetActiveTelegramGroupForSpecialization(_ context.Context, specialization string) (TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.groups {
		if g.IsActive && g.Purpose == GroupPurposeTechnician && g.Specialization != nil && *g.Specialization == specialization {
			return g, nil
		}
	}
	return TelegramGroup{}, ErrTelegramGroupNotFound
}

func (m *memoryTechStore) GetActiveTelegramGroupByPurpose(_ context.Context, purpose string) (TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.groups {
		if g.IsActive && g.Purpose == purpose {
			return g, nil
		}
	}
	return TelegramGroup{}, ErrTelegramGroupNotFound
}

func (m *memoryTechStore) UpsertTelegramGroup(_ context.Context, in UpsertTelegramGroupRecord) (TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.groups == nil {
		m.groups = make(map[int64]TelegramGroup)
	}
	if in.IsActive {
		for cid, g := range m.groups {
			sameSlot := g.Purpose == in.Purpose &&
				(in.Purpose != GroupPurposeTechnician || (g.Specialization != nil && in.Specialization != nil && *g.Specialization == *in.Specialization))
			if cid != in.ChatID && g.IsActive && sameSlot {
				g.IsActive = false
				m.groups[cid] = g
			}
		}
	}
	g, ok := m.groups[in.ChatID]
	if !ok {
		g = TelegramGroup{ID: fmt.Sprintf("grp-%d", len(m.groups)+1), ChatID: in.ChatID, CreatedAt: time.Now().UTC()}
	}
	g.Title, g.Purpose, g.Specialization, g.IsActive = in.Title, in.Purpose, in.Specialization, in.IsActive
	m.groups[in.ChatID] = g
	return g, nil
}

func (m *memoryTechStore) UpdateTelegramGroup(_ context.Context, id string, title string, chatID int64, isActive bool) (TelegramGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for cid, g := range m.groups {
		if g.ID == id {
			delete(m.groups, cid)
			g.Title, g.ChatID, g.IsActive = title, chatID, isActive
			m.groups[chatID] = g
			return g, nil
		}
	}
	return TelegramGroup{}, ErrTelegramGroupNotFound
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

type memLinkCode struct {
	techID    string
	expiresAt time.Time
}

func runTechnicianTestSuite(t *testing.T, authStore auth.Store, techStore Store) {
	t.Helper()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	authSvc := auth.NewService(authStore, clock.RealClock{}, 2*time.Hour)
	techSvc := NewService(techStore)
	authHandler := auth.NewHandler(authSvc, logger, false, nil)
	techHandler := NewHandler(techSvc, authSvc, logger)

	mux := http.NewServeMux()
	authHandler.RegisterRoutes(mux)
	techHandler.RegisterRoutes(mux)
	server := httpx.StandardMiddleware(logger, auth.ValidateCSRFOrigin([]string{"http://localhost:3000"}, mux))

	ctx := context.Background()
	passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)

	adminUser, err := authStore.CreateUser(ctx, "admin@campus.local", string(passHash), "Admin Utama", auth.RoleAdmin)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	reporterUser, err := authStore.CreateUser(ctx, "reporter@campus.local", string(passHash), "Pelapor Biasa", auth.RoleReporter)
	if err != nil {
		t.Fatalf("create reporter: %v", err)
	}
	techUser1, err := authStore.CreateUser(ctx, "tech.classroom@campus.local", string(passHash), "Teknisi Kelas Satu", auth.RoleTechnician)
	if err != nil {
		t.Fatalf("create techUser1: %v", err)
	}
	techUser2, err := authStore.CreateUser(ctx, "tech.infra@campus.local", string(passHash), "Teknisi Infra Satu", auth.RoleTechnician)
	if err != nil {
		t.Fatalf("create techUser2: %v", err)
	}
	techUser3, err := authStore.CreateUser(ctx, "tech.classroom2@campus.local", string(passHash), "Teknisi Kelas Dua", auth.RoleTechnician)
	if err != nil {
		t.Fatalf("create techUser3: %v", err)
	}

	loginCookie := func(email string) *http.Cookie {
		rawTok, _, _, err := authSvc.Login(ctx, email, "StrongPass#2026!", "test", "127.0.0.1")
		if err != nil {
			t.Fatalf("login(%s): %v", email, err)
		}
		return &http.Cookie{Name: auth.SessionCookieName, Value: rawTok}
	}

	adminCookie := loginCookie(adminUser.Email)
	reporterCookie := loginCookie(reporterUser.Email)
	tech1Cookie := loginCookie(techUser1.Email)
	tech2Cookie := loginCookie(techUser2.Email)

	doReq := func(method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", "http://localhost:3000")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}

	var tech1ID, tech2ID, tech3ID string

	// 1 & 2. Admin creates technician with CLASSROOM specialization
	t.Run("1_and_2_admin_creates_classroom_technician", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"user_id":        techUser1.ID,
			"full_name":      "Teknisi Kelas Satu",
			"specialization": SpecializationClassroom,
		}, adminCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.Specialization != SpecializationClassroom || !resp.Data.IsActive {
			t.Fatalf("unexpected technician: %+v", resp.Data)
		}
		tech1ID = resp.Data.ID
	})

	// 3. Admin creates technician with PUBLIC_INFRASTRUCTURE specialization (+ third classroom technician for pagination)
	t.Run("3_admin_creates_public_infrastructure_technician", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"user_id":        techUser2.ID,
			"full_name":      "Teknisi Infra Satu",
			"specialization": SpecializationPublicInfrastructure,
		}, adminCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.Specialization != SpecializationPublicInfrastructure {
			t.Fatalf("specialization = %q, want PUBLIC_INFRASTRUCTURE", resp.Data.Specialization)
		}
		tech2ID = resp.Data.ID

		rec3 := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"user_id":        techUser3.ID,
			"full_name":      "Teknisi Kelas Dua",
			"specialization": SpecializationClassroom,
		}, adminCookie)
		if rec3.Code != http.StatusCreated {
			t.Fatalf("create tech 3 status = %d", rec3.Code)
		}
		var resp3 struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
		tech3ID = resp3.Data.ID
		_ = tech3ID
	})

	// 4. Admin sends invalid specialization
	t.Run("4_admin_sends_invalid_specialization", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"full_name":      "Teknisi Invalid",
			"specialization": "LABORATORY_UNKNOWN",
		}, adminCookie)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	// 5. Admin creates technician profile for user with wrong role (REPORTER)
	t.Run("5_admin_creates_profile_for_non_technician_user", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"user_id":        reporterUser.ID,
			"full_name":      "Bukan Teknisi",
			"specialization": SpecializationClassroom,
		}, adminCookie)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 when user has REPORTER role (body=%s)", rec.Code, rec.Body.String())
		}
	})

	// 6. Regular user (REPORTER) attempts to create technician -> 403 FORBIDDEN
	t.Run("6_reporter_cannot_create_technician", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"full_name":      "Illegal Tech",
			"specialization": SpecializationClassroom,
		}, reporterCookie)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	// 7. Technician attempts to change their own specialization -> 403 FORBIDDEN
	t.Run("7_technician_cannot_change_own_specialization", func(t *testing.T) {
		rec := doReq(http.MethodPatch, "/api/v1/technician/profile", map[string]any{
			"full_name":      "Teknisi Kelas Satu",
			"specialization": SpecializationPublicInfrastructure,
		}, tech1Cookie)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	// 8 & 9 & 10. Admin deactivates technician; inactive technician is not eligible and cannot self-activate
	t.Run("8_9_10_admin_deactivates_and_technician_cannot_self_activate", func(t *testing.T) {
		// 9. Admin deactivates tech1
		recDeact := doReq(http.MethodPatch, "/api/v1/admin/technicians/"+tech1ID+"/status", map[string]any{
			"is_active": false,
		}, adminCookie)
		if recDeact.Code != http.StatusOK {
			t.Fatalf("deactivate status = %d, want 200 (body=%s)", recDeact.Code, recDeact.Body.String())
		}

		// 10. Inactive technician is not eligible
		if _, err := techSvc.ValidateActiveTechnician(ctx, tech1ID); !errors.Is(err, ErrTechnicianInactive) {
			t.Fatalf("expected ErrTechnicianInactive for deactivated tech, got %v", err)
		}

		// 8. Deactivated technician attempts to self-activate via PATCH /api/v1/technician/profile -> 403 FORBIDDEN
		recSelfAct := doReq(http.MethodPatch, "/api/v1/technician/profile", map[string]any{
			"full_name": "Teknisi Kelas Satu",
			"is_active": true,
		}, tech1Cookie)
		if recSelfAct.Code != http.StatusForbidden {
			t.Fatalf("self-activate status = %d, want 403", recSelfAct.Code)
		}
		// Technician also cannot call admin status endpoint -> 403 FORBIDDEN
		recAdminAct := doReq(http.MethodPatch, "/api/v1/admin/technicians/"+tech1ID+"/status", map[string]any{
			"is_active": true,
		}, tech1Cookie)
		if recAdminAct.Code != http.StatusForbidden {
			t.Fatalf("tech calling admin status endpoint = %d, want 403", recAdminAct.Code)
		}
	})

	// 11. Search active technicians by specialization (only active ones returned)
	t.Run("11_search_active_technicians_by_specialization", func(t *testing.T) {
		// tech1 is inactive CLASSROOM, tech3 is active CLASSROOM, tech2 is active PUBLIC_INFRASTRUCTURE
		activeClassroom, err := techSvc.ListActiveBySpecialization(ctx, SpecializationClassroom)
		if err != nil {
			t.Fatalf("ListActiveBySpecialization(CLASSROOM): %v", err)
		}
		if len(activeClassroom) != 1 || activeClassroom[0].ID != tech3ID {
			t.Fatalf("expected only active tech3 (%s), got %+v", tech3ID, activeClassroom)
		}

		activeInfra, err := techSvc.ListActiveBySpecialization(ctx, SpecializationPublicInfrastructure)
		if err != nil {
			t.Fatalf("ListActiveBySpecialization(PUBLIC_INFRASTRUCTURE): %v", err)
		}
		if len(activeInfra) != 1 || activeInfra[0].ID != tech2ID {
			t.Fatalf("expected active tech2 (%s), got %+v", tech2ID, activeInfra)
		}
	})

	// 12. Technician can only view and update their own profile (not admin endpoints or other technicians)
	t.Run("12_technician_views_and_updates_only_own_profile", func(t *testing.T) {
		recOwn := doReq(http.MethodGet, "/api/v1/technician/profile", nil, tech2Cookie)
		if recOwn.Code != http.StatusOK {
			t.Fatalf("GET /technician/profile status = %d, want 200", recOwn.Code)
		}
		var resp struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(recOwn.Body.Bytes(), &resp)
		if resp.Data.ID != tech2ID {
			t.Fatalf("profile ID = %q, want %q", resp.Data.ID, tech2ID)
		}

		// Technician updates own full_name (allowed field)
		recUpd := doReq(http.MethodPatch, "/api/v1/technician/profile", map[string]any{
			"full_name": "Teknisi Infra Satu (Updated)",
		}, tech2Cookie)
		if recUpd.Code != http.StatusOK {
			t.Fatalf("PATCH /technician/profile status = %d, want 200 (body=%s)", recUpd.Code, recUpd.Body.String())
		}

		// Technician cannot view another technician via admin detail endpoint
		recOther := doReq(http.MethodGet, "/api/v1/admin/technicians/"+tech1ID, nil, tech2Cookie)
		if recOther.Code != http.StatusForbidden {
			t.Fatalf("GET /admin/technicians/{id} as tech status = %d, want 403", recOther.Code)
		}
	})

	// 13. Unauthenticated user attempts to access endpoints -> 401 UNAUTHENTICATED
	t.Run("13_unauthenticated_access_rejected", func(t *testing.T) {
		for _, path := range []string{"/api/v1/admin/technicians", "/api/v1/technician/profile"} {
			rec := doReq(http.MethodGet, path, nil, nil)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("unauthenticated GET %s status = %d, want 401", path, rec.Code)
			}
		}
	})

	// 14. Pagination of technician list
	t.Run("14_pagination_technician_list", func(t *testing.T) {
		recPage1 := doReq(http.MethodGet, "/api/v1/admin/technicians?page=1&page_size=2", nil, adminCookie)
		if recPage1.Code != http.StatusOK {
			t.Fatalf("list page 1 status = %d, want 200", recPage1.Code)
		}
		var page1 struct {
			Data []Technician `json:"data"`
			Meta struct {
				Page     int `json:"page"`
				PageSize int `json:"page_size"`
				Total    int `json:"total"`
			} `json:"meta"`
		}
		_ = json.Unmarshal(recPage1.Body.Bytes(), &page1)
		if len(page1.Data) != 2 || page1.Meta.Total != 3 || page1.Meta.Page != 1 || page1.Meta.PageSize != 2 {
			t.Fatalf("unexpected page 1 response: count=%d meta=%+v", len(page1.Data), page1.Meta)
		}

		recPage2 := doReq(http.MethodGet, "/api/v1/admin/technicians?page=2&page_size=2", nil, adminCookie)
		var page2 struct {
			Data []Technician `json:"data"`
		}
		_ = json.Unmarshal(recPage2.Body.Bytes(), &page2)
		if len(page2.Data) != 1 {
			t.Fatalf("expected 1 item on page 2, got %d", len(page2.Data))
		}
	})

	// 17. Telegram-only technician onboarding: PENDING_LINK, single-use code, expiry-safe redeem, no reuse
	t.Run("17_telegram_only_technician_link_code_onboarding", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"full_name":      "Teknisi Telegram Saja",
			"specialization": SpecializationClassroom,
		}, adminCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create telegram-only tech status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		var created struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &created)
		if created.Data.OnboardingStatus != OnboardingPendingLink {
			t.Fatalf("onboarding_status = %q, want PENDING_LINK", created.Data.OnboardingStatus)
		}
		if _, err := techSvc.ValidateActiveTechnician(ctx, created.Data.ID); !errors.Is(err, ErrTechnicianInactive) {
			t.Fatalf("unlinked technician must not be eligible, got %v", err)
		}

		// Reporter cannot generate link codes
		if r := doReq(http.MethodPost, "/api/v1/admin/technicians/"+created.Data.ID+"/link-code", nil, reporterCookie); r.Code != http.StatusForbidden {
			t.Fatalf("reporter link-code status = %d, want 403", r.Code)
		}

		codeRec := doReq(http.MethodPost, "/api/v1/admin/technicians/"+created.Data.ID+"/link-code", nil, adminCookie)
		if codeRec.Code != http.StatusOK {
			t.Fatalf("link-code status = %d (body=%s)", codeRec.Code, codeRec.Body.String())
		}
		var issue struct {
			Data LinkCodeIssue `json:"data"`
		}
		_ = json.Unmarshal(codeRec.Body.Bytes(), &issue)
		if len(issue.Data.Code) != 10 || !issue.Data.ExpiresAt.After(time.Now()) {
			t.Fatalf("unexpected link code issue: %+v", issue.Data)
		}

		// Listing never exposes the raw code or hash
		listRec := doReq(http.MethodGet, "/api/v1/admin/technicians?page_size=100", nil, adminCookie)
		if strings.Contains(listRec.Body.String(), issue.Data.Code) || strings.Contains(listRec.Body.String(), "link_code_hash") {
			t.Fatal("technician list leaked activation code or hash")
		}

		if _, err := techSvc.RedeemLinkCode(ctx, "WRONG-CODE-1", 777001, "tek_tg", 777001); !errors.Is(err, ErrInvalidLinkCode) {
			t.Fatalf("wrong code err = %v, want ErrInvalidLinkCode", err)
		}

		linked, err := techSvc.RedeemLinkCode(ctx, strings.ToLower(issue.Data.Code), 777001, "tek_tg", 777001)
		if err != nil {
			t.Fatalf("redeem valid code: %v", err)
		}
		if linked.OnboardingStatus != OnboardingActive || linked.TelegramUserID == nil || *linked.TelegramUserID != 777001 {
			t.Fatalf("unexpected linked technician: %+v", linked)
		}
		if _, err := techSvc.ValidateSpecializationMatch(ctx, linked.ID, SpecializationClassroom); err != nil {
			t.Fatalf("linked technician should be eligible for CLASSROOM: %v", err)
		}
		if _, err := techSvc.RedeemLinkCode(ctx, issue.Data.Code, 777002, "other", 777002); !errors.Is(err, ErrInvalidLinkCode) {
			t.Fatalf("reused code err = %v, want ErrInvalidLinkCode", err)
		}
		byTG, err := techSvc.GetByTelegramUserID(ctx, 777001)
		if err != nil || byTG.ID != linked.ID {
			t.Fatalf("GetByTelegramUserID = %+v, %v", byTG, err)
		}

		// Expired code is rejected
		created2 := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"full_name":      "Teknisi Kode Kedaluwarsa",
			"specialization": SpecializationPublicInfrastructure,
		}, adminCookie)
		var c2 struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(created2.Body.Bytes(), &c2)
		expiredSvc := NewService(techStore).WithClock(fixedClock{t: time.Now().Add(-48 * time.Hour)})
		expiredIssue, err := expiredSvc.GenerateLinkCode(ctx, c2.Data.ID)
		if err != nil {
			t.Fatalf("generate expired code: %v", err)
		}
		if _, err := techSvc.RedeemLinkCode(ctx, expiredIssue.Code, 777003, "late", 777003); !errors.Is(err, ErrInvalidLinkCode) {
			t.Fatalf("expired code err = %v, want ErrInvalidLinkCode", err)
		}
	})

	// 18. Telegram group configuration: validation, single active slot per specialization
	t.Run("18_admin_configures_telegram_groups", func(t *testing.T) {
		bad := doReq(http.MethodPost, "/api/v1/admin/telegram-groups", map[string]any{
			"chat_id": -100111, "title": "Grup Tanpa Spesialisasi", "purpose": GroupPurposeTechnician,
		}, adminCookie)
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("technician group without specialization status = %d, want 400", bad.Code)
		}
		if r := doReq(http.MethodGet, "/api/v1/admin/telegram-groups", nil, reporterCookie); r.Code != http.StatusForbidden {
			t.Fatalf("reporter list groups status = %d, want 403", r.Code)
		}

		first := doReq(http.MethodPost, "/api/v1/admin/telegram-groups", map[string]any{
			"chat_id": -100111, "title": "Teknisi Kelas A", "purpose": GroupPurposeTechnician, "specialization": SpecializationClassroom,
		}, adminCookie)
		if first.Code != http.StatusCreated {
			t.Fatalf("create group status = %d (body=%s)", first.Code, first.Body.String())
		}
		second := doReq(http.MethodPost, "/api/v1/admin/telegram-groups", map[string]any{
			"chat_id": -100222, "title": "Teknisi Kelas B", "purpose": GroupPurposeTechnician, "specialization": SpecializationClassroom,
		}, adminCookie)
		if second.Code != http.StatusCreated {
			t.Fatalf("create second group status = %d (body=%s)", second.Code, second.Body.String())
		}
		active, err := techSvc.GetActiveTelegramGroupForSpecialization(ctx, SpecializationClassroom)
		if err != nil || active.ChatID != -100222 {
			t.Fatalf("active classroom group = %+v, %v; want chat -100222", active, err)
		}
		old, err := techSvc.GetTelegramGroupByChatID(ctx, -100111)
		if err != nil || old.IsActive {
			t.Fatalf("previous group should be deactivated, got %+v, %v", old, err)
		}

		off := false
		upd := doReq(http.MethodPatch, "/api/v1/admin/telegram-groups/"+active.ID, map[string]any{"is_active": off}, adminCookie)
		if upd.Code != http.StatusOK {
			t.Fatalf("patch group status = %d (body=%s)", upd.Code, upd.Body.String())
		}
		if _, err := techSvc.GetActiveTelegramGroupForSpecialization(ctx, SpecializationClassroom); !errors.Is(err, ErrTelegramGroupNotFound) {
			t.Fatalf("expected no active classroom group, got %v", err)
		}
	})

	// 19. Admin deletes unused technician; reporter forbidden; unknown returns 404
	t.Run("19_admin_deletes_technician", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"full_name":      "Teknisi Sementara",
			"specialization": SpecializationClassroom,
		}, adminCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create temp tech status = %d", rec.Code)
		}
		var created struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &created)

		if r := doReq(http.MethodDelete, "/api/v1/admin/technicians/"+created.Data.ID, nil, reporterCookie); r.Code != http.StatusForbidden {
			t.Fatalf("reporter delete tech status = %d, want 403", r.Code)
		}
		if r := doReq(http.MethodDelete, "/api/v1/admin/technicians/"+created.Data.ID, nil, adminCookie); r.Code != http.StatusOK {
			t.Fatalf("admin delete tech status = %d, want 200 (body=%s)", r.Code, r.Body.String())
		}
		if r := doReq(http.MethodGet, "/api/v1/admin/technicians/"+created.Data.ID, nil, adminCookie); r.Code != http.StatusNotFound {
			t.Fatalf("get deleted tech status = %d, want 404", r.Code)
		}
		if r := doReq(http.MethodDelete, "/api/v1/admin/technicians/"+created.Data.ID, nil, adminCookie); r.Code != http.StatusNotFound {
			t.Fatalf("delete missing tech status = %d, want 404", r.Code)
		}
	})

	// 16. Admin atomic provisioning of a new TECHNICIAN user account + technician profile
	// and verification that REPORTER cannot self-elevate to TECHNICIAN via public registration or admin endpoint
	t.Run("16_admin_provisions_technician_user_and_reporter_cannot_escalate", func(t *testing.T) {
		// A. Public registration strictly ignores role: "TECHNICIAN" and creates REPORTER
		regRec := doReq(http.MethodPost, "/api/v1/auth/register", map[string]any{
			"email":     "self.escalate@campus.local",
			"password":  "StrongPass#2026!",
			"full_name": "Attempted Tech",
			"role":      auth.RoleTechnician,
		}, nil)
		if regRec.Code != http.StatusCreated {
			t.Fatalf("register status = %d, want 201", regRec.Code)
		}
		var regResp struct {
			Data struct {
				User auth.User `json:"user"`
			} `json:"data"`
		}
		_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)
		if regResp.Data.User.Role != auth.RoleReporter {
			t.Fatalf("public registration allowed non-REPORTER role: %q", regResp.Data.User.Role)
		}

		// B. REPORTER cannot call POST /api/v1/admin/technicians to provision a TECHNICIAN account
		forbidRec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"email":          "illegal.provision@campus.local",
			"password":       "StrongPass#2026!",
			"full_name":      "Illegal Provision",
			"specialization": SpecializationClassroom,
		}, reporterCookie)
		if forbidRec.Code != http.StatusForbidden {
			t.Fatalf("reporter provisioning status = %d, want 403", forbidRec.Code)
		}

		// C. ADMIN atomically provisions a new TECHNICIAN user account + technician profile via email & password
		provRec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"email":          "provisioned.tech@campus.local",
			"password":       "TechSecret#2026!",
			"full_name":      "Teknisi Provisioned Admin",
			"specialization": SpecializationPublicInfrastructure,
		}, adminCookie)
		if provRec.Code != http.StatusCreated {
			t.Fatalf("admin atomic provisioning status = %d, want 201 (body=%s)", provRec.Code, provRec.Body.String())
		}
		var provResp struct {
			Data Technician `json:"data"`
		}
		_ = json.Unmarshal(provRec.Body.Bytes(), &provResp)
		if provResp.Data.UserID == nil || *provResp.Data.UserID == "" || provResp.Data.Email != "provisioned.tech@campus.local" {
			t.Fatalf("expected provisioned user_id and email, got %+v", provResp.Data)
		}

		// D. The newly provisioned technician can immediately log in via /api/v1/auth/login and access /api/v1/technician/profile
		rawTok, _, loggedInUser, err := authSvc.Login(ctx, "provisioned.tech@campus.local", "TechSecret#2026!", "test", "127.0.0.1")
		if err != nil {
			t.Fatalf("provisioned technician login failed: %v", err)
		}
		if loggedInUser.Role != auth.RoleTechnician {
			t.Fatalf("provisioned user role = %q, want TECHNICIAN", loggedInUser.Role)
		}
		provCookie := &http.Cookie{Name: auth.SessionCookieName, Value: rawTok}
		profRec := doReq(http.MethodGet, "/api/v1/technician/profile", nil, provCookie)
		if profRec.Code != http.StatusOK {
			t.Fatalf("provisioned tech GET /technician/profile = %d, want 200", profRec.Code)
		}

		// E. Duplicate email provisioning is rejected with 409 EMAIL_TAKEN
		dupRec := doReq(http.MethodPost, "/api/v1/admin/technicians", map[string]any{
			"email":          "provisioned.tech@campus.local",
			"password":       "TechSecret#2026!",
			"full_name":      "Teknisi Duplikat",
			"specialization": SpecializationClassroom,
		}, adminCookie)
		if dupRec.Code != http.StatusConflict {
			t.Fatalf("duplicate email provisioning status = %d, want 409 (body=%s)", dupRec.Code, dupRec.Body.String())
		}
	})
}

func TestTechnicianUnitAndDBError(t *testing.T) {
	mem := newMemoryTechStore()
	runTechnicianTestSuite(t, mem, mem)

	// 15. Database error handled without leaking internal details
	t.Run("15_database_error_handled_safely", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		errStore := newMemoryTechStore()
		authSvc := auth.NewService(errStore, clock.RealClock{}, 2*time.Hour)
		techSvc := NewService(errStore)
		techHandler := NewHandler(techSvc, authSvc, logger)

		passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)
		_, _ = errStore.CreateUser(context.Background(), "admin@campus.local", string(passHash), "Admin", auth.RoleAdmin)
		rawTok, _, _, _ := authSvc.Login(context.Background(), "admin@campus.local", "StrongPass#2026!", "test", "127.0.0.1")

		errStore.SetForceErr(errors.New("sensitive internal pgx connection failure details"))

		mux := http.NewServeMux()
		techHandler.RegisterRoutes(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/technicians", nil)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: rawTok})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "sensitive internal pgx") {
			t.Fatalf("leaked internal database error: %s", rec.Body.String())
		}
	})
}

func TestTechnicianPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL technician integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL technician test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL technician test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_tech_" + hex.EncodeToString(rnd[:])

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
	techRepo := NewRepository(scopedDB.Pool())
	runTechnicianTestSuite(t, authRepo, techRepo)
}
