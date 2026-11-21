package auth

import (
	"context"
	"fmt"
	"net"
	"strings"

	"ilapor/backend/internal/platform/database"
)

// Store defines the persistence contract required by the Auth service.
type Store interface {
	CreateUser(ctx context.Context, email, passwordHash, fullName, role string) (User, error)
	SeedAdminIdempotent(ctx context.Context, email, passwordHash, fullName string) (created bool, user User, err error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	GetUserByID(ctx context.Context, id string) (User, error)
	CreateSession(ctx context.Context, s Session) error
	GetSessionWithUser(ctx context.Context, tokenHash []byte) (Session, User, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
}

// Repository implements Store against PostgreSQL using pgx/v5 parameterized queries.
type Repository struct {
	q database.Querier
}

// NewRepository constructs a PostgreSQL-backed Auth repository.
func NewRepository(q database.Querier) *Repository {
	return &Repository{q: q}
}

// CreateUser inserts a new user row using parameterized SQL.
func (r *Repository) CreateUser(ctx context.Context, email, passwordHash, fullName, role string) (User, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	var u User
	err := r.q.QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name, role)
		VALUES ($1, $2, $3, $4)
		RETURNING id, email, password_hash, full_name, role, is_active, created_at, updated_at
	`, normEmail, passwordHash, strings.TrimSpace(fullName), role).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return User{}, ErrEmailTaken
		}
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

// SeedAdminIdempotent creates the bootstrap ADMIN account only if no account with that email exists.
// It never updates or resets the password of an existing user.
func (r *Repository) SeedAdminIdempotent(ctx context.Context, email, passwordHash, fullName string) (bool, User, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	var u User
	err := r.q.QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name, role)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (lower(email)) DO NOTHING
		RETURNING id, email, password_hash, full_name, role, is_active, created_at, updated_at
	`, normEmail, passwordHash, strings.TrimSpace(fullName), RoleAdmin).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt,
	)
	if err == nil {
		return true, u, nil
	}
	if !database.IsNotFound(err) {
		return false, User{}, fmt.Errorf("seed admin insert: %w", err)
	}

	existing, getErr := r.GetUserByEmail(ctx, normEmail)
	if getErr != nil {
		return false, User{}, fmt.Errorf("fetch existing seeded admin: %w", getErr)
	}
	return false, existing, nil
}

// GetUserByEmail looks up a user case-insensitively by email.
func (r *Repository) GetUserByEmail(ctx context.Context, email string) (User, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	var u User
	err := r.q.QueryRow(ctx, `
		SELECT id, email, password_hash, full_name, role, is_active, created_at, updated_at
		  FROM users
		 WHERE lower(email) = lower($1)
	`, normEmail).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return User{}, ErrInvalidCredentials
		}
		return User{}, fmt.Errorf("get user by email: %w", err)
	}
	return u, nil
}

// GetUserByID retrieves a user by primary key UUID.
func (r *Repository) GetUserByID(ctx context.Context, id string) (User, error) {
	var u User
	err := r.q.QueryRow(ctx, `
		SELECT id, email, password_hash, full_name, role, is_active, created_at, updated_at
		  FROM users
		 WHERE id = $1
	`, id).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return User{}, ErrSessionNotFound
		}
		return User{}, fmt.Errorf("get user by id: %w", err)
	}
	return u, nil
}

// CreateSession stores a session row with only the SHA-256 token hash.
func (r *Repository) CreateSession(ctx context.Context, s Session) error {
	var ipParam any
	if parsed := net.ParseIP(strings.TrimSpace(s.IP)); parsed != nil {
		ipParam = parsed.String()
	}
	var uaParam any
	if trimmedUA := strings.TrimSpace(s.UserAgent); trimmedUA != "" {
		uaParam = trimmedUA
	}

	_, err := r.q.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, created_at, expires_at, user_agent, ip)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, s.TokenHash, s.UserID, s.CreatedAt, s.ExpiresAt, uaParam, ipParam)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// GetSessionWithUser retrieves a session and its associated user by SHA-256 token hash.
func (r *Repository) GetSessionWithUser(ctx context.Context, tokenHash []byte) (Session, User, error) {
	var s Session
	var u User
	err := r.q.QueryRow(ctx, `
		SELECT s.token_hash, s.user_id, s.created_at, s.expires_at,
		       u.id, u.email, u.password_hash, u.full_name, u.role, u.is_active, u.created_at, u.updated_at
		  FROM sessions s
		  JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = $1
	`, tokenHash).Scan(
		&s.TokenHash, &s.UserID, &s.CreatedAt, &s.ExpiresAt,
		&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Session{}, User{}, ErrSessionNotFound
		}
		return Session{}, User{}, fmt.Errorf("get session with user: %w", err)
	}
	return s, u, nil
}

// DeleteSession revokes a session by its SHA-256 token hash.
func (r *Repository) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := r.q.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}
