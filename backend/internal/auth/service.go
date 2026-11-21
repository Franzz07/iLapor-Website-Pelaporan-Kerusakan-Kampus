package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/httpx"
)

// ValidationError carries field-level validation failures for 400 VALIDATION_ERROR responses.
type ValidationError struct {
	Fields []httpx.FieldError
}

func (e *ValidationError) Error() string {
	return "validation failed"
}

// Weak or default placeholder passwords rejected by SeedBootstrapAdmin.
var disallowedBootstrapPasswords = map[string]bool{
	"":            true,
	"password":    true,
	"password123": true,
	"admin":       true,
	"admin123":    true,
	"admin12345":  true,
	"12345678":    true,
	"1234567890":  true,
	"ilapor":      true,
	"ilapor123":   true,
	"change_this_admin_password_in_local_env": true,
	"ilapor_dev_local_only_change_me":         true,
	"changeme":                                true,
}

// Precomputed dummy cost-12 bcrypt hash used to equalize login response timing when email does not exist.
var dummyBcryptHash []byte

func init() {
	h, err := bcrypt.GenerateFromPassword([]byte("dummy-timing-equalizer-password"), BcryptCost)
	if err == nil {
		dummyBcryptHash = h
	}
}

// Service implements authentication, session lifecycle, and bootstrap admin seeding.
type Service struct {
	store      Store
	clk        clock.Clock
	sessionTTL time.Duration
}

// NewService constructs an Auth service.
func NewService(store Store, clk clock.Clock, sessionTTL time.Duration) *Service {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if sessionTTL <= 0 {
		sessionTTL = 24 * time.Hour
	}
	return &Service{
		store:      store,
		clk:        clk,
		sessionTTL: sessionTTL,
	}
}

// SessionTTL returns the configured session duration.
func (s *Service) SessionTTL() time.Duration {
	return s.sessionTTL
}

// RegisterReporter validates input, hashes the password with bcrypt cost 12,
// and creates a user account whose role is strictly forced to REPORTER.
func (s *Service) RegisterReporter(ctx context.Context, in RegisterInput) (User, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	fullName := strings.TrimSpace(in.FullName)
	password := in.Password

	var fieldErrs []httpx.FieldError
	if !isValidEmail(email) {
		fieldErrs = append(fieldErrs, httpx.FieldError{
			Field:   "email",
			Message: "format email tidak valid",
		})
	}
	if len(fullName) < 1 || len(fullName) > 120 {
		fieldErrs = append(fieldErrs, httpx.FieldError{
			Field:   "full_name",
			Message: "nama lengkap wajib diisi (1–120 karakter)",
		})
	}
	if len(password) < 8 || len(password) > 72 {
		fieldErrs = append(fieldErrs, httpx.FieldError{
			Field:   "password",
			Message: "password harus terdiri dari 8 hingga 72 karakter",
		})
	}
	if len(fieldErrs) > 0 {
		return User{}, &ValidationError{Fields: fieldErrs}
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost)
	if err != nil {
		return User{}, fmt.Errorf("hash password: %w", err)
	}

	// Strictly enforce RoleReporter to prevent privilege escalation / mass assignment.
	user, err := s.store.CreateUser(ctx, email, string(hashBytes), fullName, RoleReporter)
	if err != nil {
		return User{}, err
	}
	return user, nil
}

// Login authenticates a user by email and password, generating a 32-byte crypto/rand session token
// and storing only its SHA-256 hash in PostgreSQL.
func (s *Service) Login(ctx context.Context, email, password, userAgent, ip string) (rawToken string, expiresAt time.Time, user User, err error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" || password == "" {
		return "", time.Time{}, User{}, ErrInvalidCredentials
	}

	u, err := s.store.GetUserByEmail(ctx, normEmail)
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			// Mitigate timing attacks when email is not registered
			_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(password))
			return "", time.Time{}, User{}, ErrInvalidCredentials
		}
		return "", time.Time{}, User{}, err
	}

	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return "", time.Time{}, User{}, ErrInvalidCredentials
	}
	if !u.IsActive {
		return "", time.Time{}, User{}, ErrUserInactive
	}

	rawToken, tokenHash, err := GenerateSessionToken()
	if err != nil {
		return "", time.Time{}, User{}, err
	}

	now := s.clk.Now()
	expiresAt = now.Add(s.sessionTTL)

	sess := Session{
		TokenHash: tokenHash,
		UserID:    u.ID,
		CreatedAt: now,
		ExpiresAt: expiresAt,
		UserAgent: userAgent,
		IP:        ip,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return "", time.Time{}, User{}, err
	}

	return rawToken, expiresAt, u, nil
}

// AuthenticateSession validates a raw session token from the cookie against its SHA-256 hash in PostgreSQL.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (User, error) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return User{}, ErrSessionNotFound
	}
	tokenHash := HashSessionToken(trimmed)

	sess, user, err := s.store.GetSessionWithUser(ctx, tokenHash)
	if err != nil {
		return User{}, err
	}

	if !s.clk.Now().Before(sess.ExpiresAt) {
		_ = s.store.DeleteSession(ctx, tokenHash)
		return User{}, ErrSessionExpired
	}
	if !user.IsActive {
		return User{}, ErrUserInactive
	}
	return user, nil
}

// Logout revokes the session corresponding to rawToken in PostgreSQL.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil
	}
	tokenHash := HashSessionToken(trimmed)
	return s.store.DeleteSession(ctx, tokenHash)
}

// SeedBootstrapAdmin validates the bootstrap admin credentials, hashes the password with bcrypt cost 12,
// and creates the ADMIN account idempotently without modifying existing accounts.
func (s *Service) SeedBootstrapAdmin(ctx context.Context, email, password, fullName string) (created bool, user User, err error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if !isValidEmail(normEmail) {
		return false, User{}, fmt.Errorf("invalid SEED_ADMIN_EMAIL %q", normEmail)
	}
	trimmedPass := strings.TrimSpace(password)
	if len(trimmedPass) < 10 || len(trimmedPass) > 72 || disallowedBootstrapPasswords[strings.ToLower(trimmedPass)] {
		return false, User{}, ErrWeakSeedPassword
	}

	trimmedName := strings.TrimSpace(fullName)
	if trimmedName == "" {
		trimmedName = "Admin Fasilitas Kampus"
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(trimmedPass), BcryptCost)
	if err != nil {
		return false, User{}, fmt.Errorf("hash bootstrap admin password: %w", err)
	}

	return s.store.SeedAdminIdempotent(ctx, normEmail, string(hashBytes), trimmedName)
}

// GenerateSessionToken produces a 32-byte cryptographically random token (encoded as 64 hex chars)
// and its 32-byte SHA-256 hash for database storage.
func GenerateSessionToken() (rawToken string, tokenHash []byte, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", nil, fmt.Errorf("read crypto/rand session token: %w", err)
	}
	rawToken = hex.EncodeToString(raw[:])
	tokenHash = HashSessionToken(rawToken)
	return rawToken, tokenHash, nil
}

// HashSessionToken computes the SHA-256 digest of rawToken.
func HashSessionToken(rawToken string) []byte {
	sum := sha256.Sum256([]byte(rawToken))
	return sum[:]
}

func isValidEmail(email string) bool {
	if len(email) < 3 || len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return false
	}
	parts := strings.Split(email, "@")
	return len(parts) == 2 && strings.Contains(parts[1], ".")
}
