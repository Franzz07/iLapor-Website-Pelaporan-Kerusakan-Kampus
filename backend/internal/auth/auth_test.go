package auth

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

	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/migrations"
)

// fakeClock allows deterministic testing of session expiration and login rate limit recovery.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// memoryStore is a thread-safe in-memory implementation of Store for fast unit tests
// and database error injection tests.
type memoryStore struct {
	mu       sync.Mutex
	users    map[string]User    // keyed by lower(email)
	byID     map[string]User    // keyed by id
	sessions map[string]Session // keyed by hex(tokenHash)
	forceErr error
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		users:    make(map[string]User),
		byID:     make(map[string]User),
		sessions: make(map[string]Session),
	}
}

func (m *memoryStore) SetForceErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forceErr = err
}

func (m *memoryStore) CreateUser(_ context.Context, email, passwordHash, fullName, role string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return User{}, m.forceErr
	}
	norm := strings.ToLower(strings.TrimSpace(email))
	if _, exists := m.users[norm]; exists {
		return User{}, ErrEmailTaken
	}
	now := time.Now().UTC()
	u := User{
		ID:           fmt.Sprintf("user-%d", len(m.users)+1),
		Email:        norm,
		PasswordHash: passwordHash,
		FullName:     fullName,
		Role:         role,
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.users[norm] = u
	m.byID[u.ID] = u
	return u, nil
}

func (m *memoryStore) SeedAdminIdempotent(_ context.Context, email, passwordHash, fullName string) (bool, User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return false, User{}, m.forceErr
	}
	norm := strings.ToLower(strings.TrimSpace(email))
	if existing, exists := m.users[norm]; exists {
		return false, existing, nil
	}
	now := time.Now().UTC()
	u := User{
		ID:           fmt.Sprintf("user-%d", len(m.users)+1),
		Email:        norm,
		PasswordHash: passwordHash,
		FullName:     fullName,
		Role:         RoleAdmin,
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.users[norm] = u
	m.byID[u.ID] = u
	return true, u, nil
}

func (m *memoryStore) GetUserByEmail(_ context.Context, email string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return User{}, m.forceErr
	}
	norm := strings.ToLower(strings.TrimSpace(email))
	u, ok := m.users[norm]
	if !ok {
		return User{}, ErrInvalidCredentials
	}
	return u, nil
}

func (m *memoryStore) GetUserByID(_ context.Context, id string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return User{}, m.forceErr
	}
	u, ok := m.byID[id]
	if !ok {
		return User{}, ErrSessionNotFound
	}
	return u, nil
}

func (m *memoryStore) CreateSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return m.forceErr
	}
	m.sessions[hex.EncodeToString(s.TokenHash)] = s
	return nil
}

func (m *memoryStore) GetSessionWithUser(_ context.Context, tokenHash []byte) (Session, User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return Session{}, User{}, m.forceErr
	}
	s, ok := m.sessions[hex.EncodeToString(tokenHash)]
	if !ok {
		return Session{}, User{}, ErrSessionNotFound
	}
	u, ok := m.byID[s.UserID]
	if !ok {
		return Session{}, User{}, ErrSessionNotFound
	}
	return s, u, nil
}

func (m *memoryStore) DeleteSession(_ context.Context, tokenHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceErr != nil {
		return m.forceErr
	}
	delete(m.sessions, hex.EncodeToString(tokenHash))
	return nil
}

func setupTestServer(store Store, clk *fakeClock, cookieSecure bool) http.Handler {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	svc := NewService(store, clk, 2*time.Hour)
	limiter := NewLoginRateLimiter(clk, 5, 15*time.Minute)
	h := NewHandler(svc, logger, cookieSecure, limiter)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	// Protected test routes for RBAC verification
	mux.Handle("GET /api/v1/test/reporter-only", RequireRole(svc, RoleReporter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"access": "reporter"})
	})))
	mux.Handle("GET /api/v1/test/admin-only", RequireRole(svc, RoleAdmin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"access": "admin"})
	})))
	mux.Handle("GET /api/v1/test/tech-only", RequireRole(svc, RoleTechnician)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"access": "technician"})
	})))

	csrfWrapped := ValidateCSRFOrigin([]string{"http://localhost:3000"}, mux)
	return httpx.StandardMiddleware(logger, csrfWrapped)
}

func runAuthSuite(t *testing.T, store Store, inspectRawStore func(email, rawToken string)) {
	t.Helper()
	clk := newFakeClock(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
	server := setupTestServer(store, clk, true)

	doJSON := func(method, path string, body any, origin string, cookie *http.Cookie, remoteIP string) *httptest.ResponseRecorder {
		var bodyReader io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			bodyReader = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, bodyReader)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if remoteIP != "" {
			req.RemoteAddr = remoteIP + ":54321"
		} else {
			req.RemoteAddr = "127.0.0.1:54321"
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}

	// 1 & 3. Registration succeeds + prevents role mass assignment + never leaks password/password_hash
	t.Run("1_and_3_register_success_and_prevent_mass_assignment", func(t *testing.T) {
		payload := map[string]any{
			"email":     "Pelapor1@Campus.Local",
			"password":  "MahasiswaAman#2026",
			"full_name": "Budi Santoso",
			"role":      "ADMIN", // Attacker attempts privilege escalation
		}
		rec := doJSON(http.MethodPost, "/api/v1/auth/register", payload, "http://localhost:3000", nil, "10.0.0.1")
		if rec.Code != http.StatusCreated {
			t.Fatalf("register status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		rawBody := rec.Body.String()
		if strings.Contains(rawBody, "password") || strings.Contains(rawBody, "MahasiswaAman#2026") {
			t.Fatalf("response leaked password field: %s", rawBody)
		}
		var resp struct {
			Data struct {
				User User `json:"user"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal register response: %v", err)
		}
		if resp.Data.User.Role != RoleReporter {
			t.Fatalf("registered role = %q, want %q (mass assignment must be blocked)", resp.Data.User.Role, RoleReporter)
		}
		if resp.Data.User.Email != "pelapor1@campus.local" {
			t.Errorf("normalized email = %q, want pelapor1@campus.local", resp.Data.User.Email)
		}

		// Verify stored password hash in DB uses bcrypt cost 12 and is not plaintext
		storedUser, err := store.GetUserByEmail(context.Background(), "pelapor1@campus.local")
		if err != nil {
			t.Fatalf("GetUserByEmail: %v", err)
		}
		if storedUser.PasswordHash == "MahasiswaAman#2026" {
			t.Fatal("password stored in plaintext!")
		}
		cost, err := bcrypt.Cost([]byte(storedUser.PasswordHash))
		if err != nil || cost != BcryptCost {
			t.Fatalf("bcrypt cost = %d (err=%v), want %d", cost, err, BcryptCost)
		}
	})

	// 2. Duplicate email registration is rejected (case-insensitive)
	t.Run("2_register_duplicate_email_rejected", func(t *testing.T) {
		payload := map[string]any{
			"email":     "pelapor1@campus.local",
			"password":  "AnotherPass#2026",
			"full_name": "Duplikat User",
		}
		rec := doJSON(http.MethodPost, "/api/v1/auth/register", payload, "http://localhost:3000", nil, "10.0.0.1")
		if rec.Code != http.StatusConflict {
			t.Fatalf("duplicate register status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	// 11. CSRF Origin validation on state-changing endpoints
	t.Run("11_csrf_origin_validation", func(t *testing.T) {
		loginBody := map[string]string{
			"email":    "pelapor1@campus.local",
			"password": "MahasiswaAman#2026",
		}
		// Missing Origin and Referer -> 403
		recNoOrigin := doJSON(http.MethodPost, "/api/v1/auth/login", loginBody, "", nil, "10.0.0.2")
		if recNoOrigin.Code != http.StatusForbidden {
			t.Fatalf("missing origin status = %d, want 403", recNoOrigin.Code)
		}
		// Malicious Origin -> 403
		recEvilOrigin := doJSON(http.MethodPost, "/api/v1/auth/login", loginBody, "https://attacker.example.com", nil, "10.0.0.2")
		if recEvilOrigin.Code != http.StatusForbidden {
			t.Fatalf("evil origin status = %d, want 403", recEvilOrigin.Code)
		}
	})

	// 5. Login with wrong password or unknown email returns generic 401 message
	t.Run("5_login_wrong_password_and_unknown_email", func(t *testing.T) {
		recWrongPass := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    "pelapor1@campus.local",
			"password": "WrongPassword123!",
		}, "http://localhost:3000", nil, "10.0.0.3")
		if recWrongPass.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password status = %d, want 401", recWrongPass.Code)
		}

		recUnknownEmail := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    "nobody@campus.local",
			"password": "WrongPassword123!",
		}, "http://localhost:3000", nil, "10.0.0.3")
		if recUnknownEmail.Code != http.StatusUnauthorized {
			t.Fatalf("unknown email status = %d, want 401", recUnknownEmail.Code)
		}

		var env1, env2 httpx.ErrorEnvelope
		_ = json.Unmarshal(recWrongPass.Body.Bytes(), &env1)
		_ = json.Unmarshal(recUnknownEmail.Body.Bytes(), &env2)
		if env1.Error.Message != env2.Error.Message {
			t.Errorf("error messages differ (user enumeration risk): %q vs %q", env1.Error.Message, env2.Error.Message)
		}
	})

	// 6. Login rate limiting and recovery after window
	t.Run("6_login_rate_limiting_and_recovery", func(t *testing.T) {
		ip := "10.0.0.99"
		for i := 1; i <= 5; i++ {
			rec := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
				"email":    "pelapor1@campus.local",
				"password": "WrongPassword123!",
			}, "http://localhost:3000", nil, ip)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d status = %d, want 401", i, rec.Code)
			}
		}
		// 6th attempt within 15m window -> 429 RATE_LIMITED
		recBlocked := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    "pelapor1@campus.local",
			"password": "MahasiswaAman#2026",
		}, "http://localhost:3000", nil, ip)
		if recBlocked.Code != http.StatusTooManyRequests {
			t.Fatalf("6th attempt status = %d, want 429", recBlocked.Code)
		}
		if recBlocked.Header().Get("Retry-After") == "" {
			t.Error("expected Retry-After header on 429 response")
		}

		// Advance clock past 15-minute window -> login recovers
		clk.Advance(16 * time.Minute)
		recRecovered := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    "pelapor1@campus.local",
			"password": "MahasiswaAman#2026",
		}, "http://localhost:3000", nil, ip)
		if recRecovered.Code != http.StatusOK {
			t.Fatalf("post-window recovery login status = %d, want 200 (body=%s)", recRecovered.Code, recRecovered.Body.String())
		}
	})

	// 4, 7, 8, 9. Login success, session cookie attributes, SHA-256 hash storage, valid session, logout revocation, and session expiry
	t.Run("4_7_8_9_login_session_lifecycle_and_logout", func(t *testing.T) {
		recLogin := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    "pelapor1@campus.local",
			"password": "MahasiswaAman#2026",
		}, "http://localhost:3000", nil, "10.0.0.10")
		if recLogin.Code != http.StatusOK {
			t.Fatalf("login status = %d, want 200", recLogin.Code)
		}

		var sessionCookie *http.Cookie
		for _, c := range recLogin.Result().Cookies() {
			if c.Name == SessionCookieName {
				sessionCookie = c
				break
			}
		}
		if sessionCookie == nil {
			t.Fatal("expected ilapor_session cookie to be set")
		}
		if !sessionCookie.HttpOnly {
			t.Error("expected session cookie HttpOnly=true")
		}
		if sessionCookie.SameSite != http.SameSiteLaxMode {
			t.Errorf("SameSite = %v, want SameSiteLaxMode", sessionCookie.SameSite)
		}
		if !sessionCookie.Secure {
			t.Error("expected session cookie Secure=true when configured")
		}
		// 32 random bytes encoded as hex = 64 chars
		if len(sessionCookie.Value) != 64 {
			t.Errorf("raw token length = %d, want 64 hex chars (32 bytes)", len(sessionCookie.Value))
		}

		if inspectRawStore != nil {
			inspectRawStore("pelapor1@campus.local", sessionCookie.Value)
		}

		// 7. Valid session on GET /api/v1/auth/me
		recMe := doJSON(http.MethodGet, "/api/v1/auth/me", nil, "", sessionCookie, "10.0.0.10")
		if recMe.Code != http.StatusOK {
			t.Fatalf("GET /me status = %d, want 200 (body=%s)", recMe.Code, recMe.Body.String())
		}

		// 9. Logout revokes session in database
		recLogout := doJSON(http.MethodPost, "/api/v1/auth/logout", nil, "http://localhost:3000", sessionCookie, "10.0.0.10")
		if recLogout.Code != http.StatusOK {
			t.Fatalf("POST /logout status = %d, want 200 (body=%s)", recLogout.Code, recLogout.Body.String())
		}

		// Replaying the revoked session cookie must return 401
		recAfterLogout := doJSON(http.MethodGet, "/api/v1/auth/me", nil, "", sessionCookie, "10.0.0.10")
		if recAfterLogout.Code != http.StatusUnauthorized {
			t.Fatalf("GET /me after logout status = %d, want 401", recAfterLogout.Code)
		}

		// 8. Session expiration test: login again, advance clock past 2h TTL -> 401
		recLogin2 := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email":    "pelapor1@campus.local",
			"password": "MahasiswaAman#2026",
		}, "http://localhost:3000", nil, "10.0.0.11")
		var cookie2 *http.Cookie
		for _, c := range recLogin2.Result().Cookies() {
			if c.Name == SessionCookieName {
				cookie2 = c
				break
			}
		}
		clk.Advance(2*time.Hour + time.Minute)
		recExpired := doJSON(http.MethodGet, "/api/v1/auth/me", nil, "", cookie2, "10.0.0.11")
		if recExpired.Code != http.StatusUnauthorized {
			t.Fatalf("GET /me with expired session status = %d, want 401", recExpired.Code)
		}
	})

	// 12 & 13. Seeder security, idempotency, and preservation of existing admin password
	t.Run("12_13_seeder_security_idempotency_and_password_preservation", func(t *testing.T) {
		svc := NewService(store, clk, 2*time.Hour)

		// Reject empty or placeholder passwords
		for _, weak := range []string{"", "short", "admin123", "password", "change_this_admin_password_in_local_env"} {
			if _, _, err := svc.SeedBootstrapAdmin(context.Background(), "admin@campus.local", weak, "Admin"); !errors.Is(err, ErrWeakSeedPassword) {
				t.Fatalf("SeedBootstrapAdmin(%q) expected ErrWeakSeedPassword, got %v", weak, err)
			}
		}

		// First run creates ADMIN
		origPass := "AdminKampus#Strong2026!"
		created, adminUser, err := svc.SeedBootstrapAdmin(context.Background(), "admin@campus.local", origPass, "Admin Utama")
		if err != nil {
			t.Fatalf("first SeedBootstrapAdmin failed: %v", err)
		}
		if !created || adminUser.Role != RoleAdmin {
			t.Fatalf("expected created=true, role=ADMIN; got created=%v, role=%s", created, adminUser.Role)
		}
		origHash := adminUser.PasswordHash

		// Second run with DIFFERENT password must NOT reset existing admin's password!
		created2, adminUser2, err := svc.SeedBootstrapAdmin(context.Background(), "ADMIN@campus.local", "AttemptToOverwrite#9999!", "Admin Baru")
		if err != nil {
			t.Fatalf("second SeedBootstrapAdmin failed: %v", err)
		}
		if created2 {
			t.Fatal("expected created2=false on second seed run")
		}
		if adminUser2.PasswordHash != origHash {
			t.Fatal("seeder overwrote existing admin password hash!")
		}

		// Verify login works with original password and FAILS with the second password
		if _, _, _, err := svc.Login(context.Background(), "admin@campus.local", origPass, "test", "127.0.0.1"); err != nil {
			t.Fatalf("expected login with original admin password to succeed, got %v", err)
		}
		if _, _, _, err := svc.Login(context.Background(), "admin@campus.local", "AttemptToOverwrite#9999!", "test", "127.0.0.1"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected login with second seed password to fail, got %v", err)
		}
	})

	// 10. RBAC enforcement across REPORTER, ADMIN, and TECHNICIAN roles
	t.Run("10_rbac_each_role", func(t *testing.T) {
		// Create a TECHNICIAN user directly in store
		techHash, _ := bcrypt.GenerateFromPassword([]byte("TeknisiAman#2026!"), BcryptCost)
		_, err := store.CreateUser(context.Background(), "tech1@campus.local", string(techHash), "Teknisi Satu", RoleTechnician)
		if err != nil {
			t.Fatalf("create technician user: %v", err)
		}

		loginAs := func(email, password, ip string) *http.Cookie {
			rec := doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
				"email":    email,
				"password": password,
			}, "http://localhost:3000", nil, ip)
			if rec.Code != http.StatusOK {
				t.Fatalf("loginAs(%s) status = %d", email, rec.Code)
			}
			for _, c := range rec.Result().Cookies() {
				if c.Name == SessionCookieName {
					return c
				}
			}
			t.Fatalf("no session cookie for %s", email)
			return nil
		}

		reporterCookie := loginAs("pelapor1@campus.local", "MahasiswaAman#2026", "10.0.1.1")
		adminCookie := loginAs("admin@campus.local", "AdminKampus#Strong2026!", "10.0.1.2")
		techCookie := loginAs("tech1@campus.local", "TeknisiAman#2026!", "10.0.1.3")

		cases := []struct {
			name       string
			path       string
			cookie     *http.Cookie
			wantStatus int
		}{
			{"unauthenticated on reporter route", "/api/v1/test/reporter-only", nil, http.StatusUnauthorized},
			{"reporter on reporter route", "/api/v1/test/reporter-only", reporterCookie, http.StatusOK},
			{"reporter on admin route", "/api/v1/test/reporter-only", adminCookie, http.StatusForbidden},
			{"admin on admin route", "/api/v1/test/admin-only", adminCookie, http.StatusOK},
			{"reporter on admin route denied", "/api/v1/test/admin-only", reporterCookie, http.StatusForbidden},
			{"technician on admin route denied", "/api/v1/test/admin-only", techCookie, http.StatusForbidden},
			{"technician on technician route", "/api/v1/test/tech-only", techCookie, http.StatusOK},
			{"admin on technician route denied", "/api/v1/test/tech-only", adminCookie, http.StatusForbidden},
		}

		for _, tc := range cases {
			rec := doJSON(http.MethodGet, tc.path, nil, "", tc.cookie, "10.0.1.10")
			if rec.Code != tc.wantStatus {
				t.Errorf("%s: GET %s status = %d, want %d", tc.name, tc.path, rec.Code, tc.wantStatus)
			}
		}
	})
}

func TestAuthUnitAndDatabaseErrorHandling(t *testing.T) {
	mem := newMemoryStore()
	runAuthSuite(t, mem, nil)

	// 14. Database error handling test
	t.Run("14_database_error_handling", func(t *testing.T) {
		clk := newFakeClock(time.Now().UTC())
		errStore := newMemoryStore()
		errStore.SetForceErr(errors.New("simulated database connection loss"))
		server := setupTestServer(errStore, clk, false)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register",
			strings.NewReader(`{"email":"new@campus.local","password":"ValidPassword123!","full_name":"Test"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:3000")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("register on DB failure status = %d, want 500", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "simulated database connection loss") {
			t.Fatalf("500 response leaked internal DB error details: %s", rec.Body.String())
		}
	})
}

func TestTrustedProxySpoofingAndTwoClientsAndCookieSecure(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	store := newMemoryStore()
	// Configure server in local development mode (cookieSecure = false)
	server := setupTestServer(store, clk, false)

	// Register a valid user first
	regBody := `{"email":"proxytest@campus.local","password":"ValidPassword#2026","full_name":"Proxy Tester"}`
	regReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(regBody))
	regReq.Header.Set("Content-Type", "application/json")
	regReq.Header.Set("Origin", "http://localhost:3000")
	regReq.RemoteAddr = "127.0.0.1:40000"
	regRec := httptest.NewRecorder()
	server.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("setup register status = %d", regRec.Code)
	}

	t.Run("untrusted_peer_cannot_bypass_rate_limit_by_spoofing_XFF", func(t *testing.T) {
		// Peer 198.51.100.77 is NOT in DefaultTrustedProxyCIDRs (127.0.0.1/32, ::1/128, 172.16.0.0/12).
		// Attacker rotates X-Forwarded-For and X-Real-IP on every request.
		for i := 1; i <= 5; i++ {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				strings.NewReader(`{"email":"proxytest@campus.local","password":"wrong"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:3000")
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i))
			req.Header.Set("X-Real-IP", fmt.Sprintf("203.0.113.%d", i+100))
			req.RemoteAddr = "198.51.100.77:55555"
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d from untrusted peer status = %d, want 401", i, rec.Code)
			}
		}

		// 6th attempt with yet another spoofed X-Forwarded-For must be blocked (429)
		req6 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"email":"proxytest@campus.local","password":"ValidPassword#2026"}`))
		req6.Header.Set("Content-Type", "application/json")
		req6.Header.Set("Origin", "http://localhost:3000")
		req6.Header.Set("X-Forwarded-For", "203.0.113.250")
		req6.RemoteAddr = "198.51.100.77:55556"
		rec6 := httptest.NewRecorder()
		server.ServeHTTP(rec6, req6)
		if rec6.Code != http.StatusTooManyRequests {
			t.Fatalf("6th attempt with spoofed XFF from untrusted peer status = %d, want 429", rec6.Code)
		}
	})

	t.Run("two_distinct_clients_behind_trusted_nextjs_proxy_and_spoofed_prefix_rejection", func(t *testing.T) {
		// Both requests arrive from the trusted Next.js container IP 172.20.0.3 (in 172.16.0.0/12).
		// Client A (real IP 198.51.100.10) attempts to spoof a rotating prefix in X-Forwarded-For.
		// TrustedProxyChecker takes the rightmost hop (198.51.100.10) set by the trusted proxy.
		for i := 1; i <= 5; i++ {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				strings.NewReader(`{"email":"proxytest@campus.local","password":"wrong"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:3000")
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("8.8.4.%d, 198.51.100.10", i))
			req.RemoteAddr = "172.20.0.3:41000"
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("Client A attempt %d status = %d, want 401", i, rec.Code)
			}
		}

		// Client A's 6th attempt via Next.js proxy is rate-limited (429)
		reqA6 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"email":"proxytest@campus.local","password":"ValidPassword#2026"}`))
		reqA6.Header.Set("Content-Type", "application/json")
		reqA6.Header.Set("Origin", "http://localhost:3000")
		reqA6.Header.Set("X-Forwarded-For", "9.9.9.9, 198.51.100.10")
		reqA6.RemoteAddr = "172.20.0.3:41001"
		recA6 := httptest.NewRecorder()
		server.ServeHTTP(recA6, reqA6)
		if recA6.Code != http.StatusTooManyRequests {
			t.Fatalf("Client A 6th attempt status = %d, want 429", recA6.Code)
		}

		// Meanwhile, Client B (real IP 198.51.100.20) behind the SAME Next.js proxy container
		// (172.20.0.3) is NOT rate-limited and logs in successfully with cookieSecure=false in dev mode!
		reqB := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"email":"proxytest@campus.local","password":"ValidPassword#2026"}`))
		reqB.Header.Set("Content-Type", "application/json")
		reqB.Header.Set("Origin", "http://localhost:3000")
		reqB.Header.Set("X-Forwarded-For", "198.51.100.20")
		reqB.RemoteAddr = "172.20.0.3:41002"
		recB := httptest.NewRecorder()
		server.ServeHTTP(recB, reqB)
		if recB.Code != http.StatusOK {
			t.Fatalf("Client B login status = %d, want 200 (body=%s)", recB.Code, recB.Body.String())
		}

		var devCookie *http.Cookie
		for _, c := range recB.Result().Cookies() {
			if c.Name == SessionCookieName {
				devCookie = c
				break
			}
		}
		if devCookie == nil {
			t.Fatal("expected session cookie for Client B")
		}
		if devCookie.Secure {
			t.Error("expected Cookie.Secure=false in local HTTP development mode")
		}
		if !devCookie.HttpOnly || devCookie.SameSite != http.SameSiteLaxMode || devCookie.Path != "/" {
			t.Errorf("unexpected cookie flags: HttpOnly=%v SameSite=%v Path=%q", devCookie.HttpOnly, devCookie.SameSite, devCookie.Path)
		}
	})
}

func TestAuthPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL auth integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL auth integration test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL auth integration test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_auth_" + hex.EncodeToString(rnd[:])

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

	repo := NewRepository(scopedDB.Pool())
	runAuthSuite(t, repo, func(_ string, rawToken string) {
		// Verify directly in PostgreSQL sessions table that rawToken is NOT stored, only SHA-256 token_hash
		var rawCount int
		_ = scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(rawToken)).Scan(&rawCount)
		if rawCount != 0 {
			t.Fatal("raw session token was found in PostgreSQL sessions.token_hash!")
		}
		expectedHash := HashSessionToken(rawToken)
		var hashedCount int
		err := scopedDB.Pool().QueryRow(ctx, `SELECT count(*) FROM sessions WHERE token_hash = $1`, expectedHash).Scan(&hashedCount)
		if err != nil || hashedCount != 1 {
			t.Fatalf("expected 1 row matching SHA-256 token_hash in PostgreSQL, got count=%d err=%v", hashedCount, err)
		}
	})
}
