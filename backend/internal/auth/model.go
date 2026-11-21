package auth

import (
	"errors"
	"time"
)

// Roles supported by the application RBAC policy.
const (
	RoleReporter   = "REPORTER"
	RoleAdmin      = "ADMIN"
	RoleTechnician = "TECHNICIAN"
)

// BcryptCost enforces cost factor 12 for password hashing as required by security specifications.
const BcryptCost = 12

// SessionCookieName is the host-only HttpOnly session cookie name.
const SessionCookieName = "ilapor_session"

var (
	// ErrEmailTaken is returned when registering with an already registered email.
	ErrEmailTaken = errors.New("email already registered")

	// ErrInvalidCredentials is returned on failed login without revealing whether the email exists.
	ErrInvalidCredentials = errors.New("invalid email or password")

	// ErrSessionNotFound is returned when a session token does not exist in PostgreSQL.
	ErrSessionNotFound = errors.New("session not found")

	// ErrSessionExpired is returned when a session's expires_at timestamp is in the past.
	ErrSessionExpired = errors.New("session expired")

	// ErrUserInactive is returned when an authenticated user's account has been disabled.
	ErrUserInactive = errors.New("user account is inactive")

	// ErrWeakSeedPassword is returned when the bootstrap admin password is empty or a known placeholder.
	ErrWeakSeedPassword = errors.New("weak or placeholder bootstrap admin password")
)

// User represents an application user account.
// PasswordHash carries json:"-" so it is never serialized in any API response.
type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	FullName     string    `json:"full_name"`
	Role         string    `json:"role"`
	IsActive     bool      `json:"is_active"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Session represents a server-side session persisted in PostgreSQL.
// Only the SHA-256 TokenHash is persisted in the database; the raw 32-byte token lives only in the HttpOnly cookie.
type Session struct {
	TokenHash []byte
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	UserAgent string
	IP        string
}

// RegisterInput holds the validated fields for public reporter registration.
type RegisterInput struct {
	Email    string
	Password string
	FullName string
}
