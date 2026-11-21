package technician

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/database"
)

// Store defines the persistence contract for the Technician module.
type Store interface {
	Create(ctx context.Context, in CreateRecord) (Technician, error)
	GetByID(ctx context.Context, id string) (Technician, error)
	GetByUserID(ctx context.Context, userID string) (Technician, error)
	UpdateProfileName(ctx context.Context, id string, fullName string) (Technician, error)
	SetActiveStatus(ctx context.Context, id string, isActive bool) (Technician, error)
	UpdateAdminFields(ctx context.Context, id string, fullName string, specialization string, isActive bool) (Technician, error)
	List(ctx context.Context, filter ListFilter) ([]Technician, int, error)
	ListActiveBySpecialization(ctx context.Context, specialization string) ([]Technician, error)
}

// Repository implements Store against PostgreSQL using pgx/v5 parameterized queries.
type Repository struct {
	q database.Querier
}

// NewRepository constructs a PostgreSQL-backed Technician repository.
func NewRepository(q database.Querier) *Repository {
	return &Repository{q: q}
}

// Create inserts a technician profile. If in.Email and in.PasswordHash are supplied without in.UserID,
// it atomically provisions a new users row with role TECHNICIAN and links it to the technician profile
// inside a single transaction. If in.UserID is supplied, it verifies the user has role TECHNICIAN.
func (r *Repository) Create(ctx context.Context, in CreateRecord) (Technician, error) {
	if txBeginner, ok := r.q.(interface {
		BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
	}); ok {
		tx, err := txBeginner.BeginTx(ctx, pgx.TxOptions{})
		if err != nil {
			return Technician{}, fmt.Errorf("begin create technician tx: %w", err)
		}
		defer func() {
			_ = tx.Rollback(ctx)
		}()

		created, err := createTechnicianWithQuerier(ctx, tx, in)
		if err != nil {
			return Technician{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return Technician{}, fmt.Errorf("commit create technician tx: %w", err)
		}
		return created, nil
	}
	return createTechnicianWithQuerier(ctx, r.q, in)
}

func createTechnicianWithQuerier(ctx context.Context, q database.Querier, in CreateRecord) (Technician, error) {
	var userEmail string
	if in.Email != "" && in.PasswordHash != "" && (in.UserID == nil || strings.TrimSpace(*in.UserID) == "") {
		var provisionedUserID string
		err := q.QueryRow(ctx, `
			INSERT INTO users (email, password_hash, full_name, role, is_active)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, email
		`, strings.ToLower(strings.TrimSpace(in.Email)), in.PasswordHash, strings.TrimSpace(in.FullName), auth.RoleTechnician, in.IsActive).Scan(
			&provisionedUserID, &userEmail,
		)
		if err != nil {
			if database.IsUniqueViolation(err) {
				return Technician{}, auth.ErrEmailTaken
			}
			return Technician{}, fmt.Errorf("provision technician user account: %w", err)
		}
		in.UserID = &provisionedUserID
	} else if in.UserID != nil && strings.TrimSpace(*in.UserID) != "" {
		uid := strings.TrimSpace(*in.UserID)
		in.UserID = &uid

		var role string
		err := q.QueryRow(ctx, `
			SELECT role, email FROM users WHERE id = $1
		`, uid).Scan(&role, &userEmail)
		if err != nil {
			if database.IsNotFound(err) {
				return Technician{}, ErrUserNotFound
			}
			return Technician{}, fmt.Errorf("verify technician user role: %w", err)
		}
		if role != auth.RoleTechnician {
			return Technician{}, ErrInvalidUserRoleForTechnician
		}
	}

	onboardingStatus := OnboardingActive
	if !in.IsActive {
		onboardingStatus = OnboardingDisabled
	}

	var t Technician
	err := q.QueryRow(ctx, `
		INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, user_id, full_name, COALESCE(specialization, ''), is_active, onboarding_status, created_at, updated_at
	`, in.UserID, strings.TrimSpace(in.FullName), in.Specialization, in.IsActive, onboardingStatus).Scan(
		&t.ID, &t.UserID, &t.FullName, &t.Specialization, &t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return Technician{}, ErrTechnicianAlreadyExists
		}
		if database.IsForeignKeyViolation(err) {
			return Technician{}, ErrUserNotFound
		}
		return Technician{}, fmt.Errorf("create technician: %w", err)
	}
	t.Email = userEmail
	return t, nil
}

// GetByID retrieves a technician profile by technician UUID.
func (r *Repository) GetByID(ctx context.Context, id string) (Technician, error) {
	var t Technician
	err := r.q.QueryRow(ctx, `
		SELECT t.id, t.user_id, COALESCE(u.email, ''), t.full_name, COALESCE(t.specialization, ''),
		       t.is_active, t.onboarding_status, t.created_at, t.updated_at
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.id = $1
	`, strings.TrimSpace(id)).Scan(
		&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
		&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("get technician by id: %w", err)
	}
	return t, nil
}

// GetByUserID retrieves a technician profile by linked user UUID.
func (r *Repository) GetByUserID(ctx context.Context, userID string) (Technician, error) {
	var t Technician
	err := r.q.QueryRow(ctx, `
		SELECT t.id, t.user_id, COALESCE(u.email, ''), t.full_name, COALESCE(t.specialization, ''),
		       t.is_active, t.onboarding_status, t.created_at, t.updated_at
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.user_id = $1
	`, strings.TrimSpace(userID)).Scan(
		&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
		&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("get technician by user id: %w", err)
	}
	return t, nil
}

// UpdateProfileName updates only the technician's full_name (safe for technician self-update).
func (r *Repository) UpdateProfileName(ctx context.Context, id string, fullName string) (Technician, error) {
	var t Technician
	err := r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET full_name = $2,
		       updated_at = now()
		 WHERE t.id = $1
		RETURNING t.id, t.user_id,
		          COALESCE((SELECT email FROM users WHERE id = t.user_id), ''),
		          t.full_name, COALESCE(t.specialization, ''), t.is_active, t.onboarding_status, t.created_at, t.updated_at
	`, strings.TrimSpace(id), strings.TrimSpace(fullName)).Scan(
		&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
		&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("update technician profile name: %w", err)
	}
	return t, nil
}

// SetActiveStatus enables or disables a technician account (admin-only operation).
func (r *Repository) SetActiveStatus(ctx context.Context, id string, isActive bool) (Technician, error) {
	onboardingStatus := OnboardingActive
	if !isActive {
		onboardingStatus = OnboardingDisabled
	}

	var t Technician
	err := r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET is_active = $2,
		       onboarding_status = $3,
		       updated_at = now()
		 WHERE t.id = $1
		RETURNING t.id, t.user_id,
		          COALESCE((SELECT email FROM users WHERE id = t.user_id), ''),
		          t.full_name, COALESCE(t.specialization, ''), t.is_active, t.onboarding_status, t.created_at, t.updated_at
	`, strings.TrimSpace(id), isActive, onboardingStatus).Scan(
		&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
		&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("set technician active status: %w", err)
	}
	return t, nil
}

// UpdateAdminFields updates full_name, specialization, and is_active by an administrator.
func (r *Repository) UpdateAdminFields(ctx context.Context, id string, fullName string, specialization string, isActive bool) (Technician, error) {
	onboardingStatus := OnboardingActive
	if !isActive {
		onboardingStatus = OnboardingDisabled
	}

	var t Technician
	err := r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET full_name = $2,
		       specialization = $3,
		       is_active = $4,
		       onboarding_status = $5,
		       updated_at = now()
		 WHERE t.id = $1
		RETURNING t.id, t.user_id,
		          COALESCE((SELECT email FROM users WHERE id = t.user_id), ''),
		          t.full_name, COALESCE(t.specialization, ''), t.is_active, t.onboarding_status, t.created_at, t.updated_at
	`, strings.TrimSpace(id), strings.TrimSpace(fullName), specialization, isActive, onboardingStatus).Scan(
		&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
		&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("update technician admin fields: %w", err)
	}
	return t, nil
}

// List returns a paginated slice of technicians and the total matching count using parameterized queries.
func (r *Repository) List(ctx context.Context, filter ListFilter) ([]Technician, int, error) {
	var specParam any
	if strings.TrimSpace(filter.Specialization) != "" {
		specParam = strings.TrimSpace(filter.Specialization)
	}
	var activeParam any
	if filter.IsActive != nil {
		activeParam = *filter.IsActive
	}

	var total int
	err := r.q.QueryRow(ctx, `
		SELECT count(*)
		  FROM technicians t
		 WHERE ($1::text IS NULL OR t.specialization = $1)
		   AND ($2::boolean IS NULL OR t.is_active = $2)
	`, specParam, activeParam).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count technicians: %w", err)
	}

	offset := (filter.Page - 1) * filter.PageSize
	rows, err := r.q.Query(ctx, `
		SELECT t.id, t.user_id, COALESCE(u.email, ''), t.full_name, COALESCE(t.specialization, ''),
		       t.is_active, t.onboarding_status, t.created_at, t.updated_at
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE ($1::text IS NULL OR t.specialization = $1)
		   AND ($2::boolean IS NULL OR t.is_active = $2)
		 ORDER BY t.created_at DESC, t.id ASC
		 LIMIT $3 OFFSET $4
	`, specParam, activeParam, filter.PageSize, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("query technicians list: %w", err)
	}
	defer rows.Close()

	list := make([]Technician, 0)
	for rows.Next() {
		var t Technician
		if err := rows.Scan(
			&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
			&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan technician row: %w", err)
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate technician rows: %w", err)
	}
	return list, total, nil
}

// ListActiveBySpecialization returns all active technicians matching the given specialization.
func (r *Repository) ListActiveBySpecialization(ctx context.Context, specialization string) ([]Technician, error) {
	rows, err := r.q.Query(ctx, `
		SELECT t.id, t.user_id, COALESCE(u.email, ''), t.full_name, COALESCE(t.specialization, ''),
		       t.is_active, t.onboarding_status, t.created_at, t.updated_at
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.is_active = true
		   AND t.specialization = $1
		 ORDER BY t.created_at ASC, t.id ASC
	`, strings.TrimSpace(specialization))
	if err != nil {
		return nil, fmt.Errorf("query active technicians by specialization: %w", err)
	}
	defer rows.Close()

	list := make([]Technician, 0)
	for rows.Next() {
		var t Technician
		if err := rows.Scan(
			&t.ID, &t.UserID, &t.Email, &t.FullName, &t.Specialization,
			&t.IsActive, &t.OnboardingStatus, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan active technician: %w", err)
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active technicians: %w", err)
	}
	return list, nil
}
