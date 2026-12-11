package technician

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/database"
)

// Store defines the persistence contract for the Technician and Telegram Group module.
type Store interface {
	Create(ctx context.Context, in CreateRecord) (Technician, error)
	GetByID(ctx context.Context, id string) (Technician, error)
	GetByUserID(ctx context.Context, userID string) (Technician, error)
	GetByTelegramUserID(ctx context.Context, telegramUserID int64) (Technician, error)
	UpdateProfileName(ctx context.Context, id string, fullName string) (Technician, error)
	SetActiveStatus(ctx context.Context, id string, isActive bool) (Technician, error)
	UpdateAdminFields(ctx context.Context, id string, fullName string, specialization string, isActive bool) (Technician, error)
	Delete(ctx context.Context, id string) error
	List(ctx context.Context, filter ListFilter) ([]Technician, int, error)
	ListActiveBySpecialization(ctx context.Context, specialization string) ([]Technician, error)
	SaveLinkCode(ctx context.Context, id string, codeHash []byte, expiresAt time.Time) error
	RedeemLinkCode(ctx context.Context, in RedeemLinkCodeInput) (Technician, error)
	SetPendingAfterReport(ctx context.Context, technicianID string, reportID *string) error

	ListTelegramGroups(ctx context.Context) ([]TelegramGroup, error)
	GetTelegramGroupByID(ctx context.Context, id string) (TelegramGroup, error)
	GetTelegramGroupByChatID(ctx context.Context, chatID int64) (TelegramGroup, error)
	GetActiveTelegramGroupForSpecialization(ctx context.Context, specialization string) (TelegramGroup, error)
	GetActiveTelegramGroupByPurpose(ctx context.Context, purpose string) (TelegramGroup, error)
	UpsertTelegramGroup(ctx context.Context, in UpsertTelegramGroupRecord) (TelegramGroup, error)
	UpdateTelegramGroup(ctx context.Context, id string, title string, chatID int64, isActive bool) (TelegramGroup, error)
}

// Repository implements Store against PostgreSQL using pgx/v5 parameterized queries.
type Repository struct {
	q database.Querier
}

// NewRepository constructs a PostgreSQL-backed Technician repository.
func NewRepository(q database.Querier) *Repository {
	return &Repository{q: q}
}

const technicianReturningCols = `
	t.id,
	t.user_id,
	COALESCE((SELECT email FROM users WHERE id = t.user_id), ''),
	t.full_name,
	COALESCE(t.specialization, ''),
	t.telegram_user_id,
	COALESCE(t.telegram_username, ''),
	t.telegram_private_chat_id,
	t.pending_after_report_id,
	(t.link_code_hash IS NOT NULL AND t.link_code_expires_at > now()),
	t.link_code_expires_at,
	t.is_active,
	t.onboarding_status,
	t.created_at,
	t.updated_at
`

const technicianSelectCols = `
	t.id,
	t.user_id,
	COALESCE(u.email, ''),
	t.full_name,
	COALESCE(t.specialization, ''),
	t.telegram_user_id,
	COALESCE(t.telegram_username, ''),
	t.telegram_private_chat_id,
	t.pending_after_report_id,
	(t.link_code_hash IS NOT NULL AND t.link_code_expires_at > now()),
	t.link_code_expires_at,
	t.is_active,
	t.onboarding_status,
	t.created_at,
	t.updated_at
`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTechnician(row rowScanner) (Technician, error) {
	var t Technician
	err := row.Scan(
		&t.ID,
		&t.UserID,
		&t.Email,
		&t.FullName,
		&t.Specialization,
		&t.TelegramUserID,
		&t.TelegramUsername,
		&t.TelegramPrivateChatID,
		&t.PendingAfterReportID,
		&t.HasActiveLinkCode,
		&t.LinkCodeExpiresAt,
		&t.IsActive,
		&t.OnboardingStatus,
		&t.CreatedAt,
		&t.UpdatedAt,
	)
	return t, err
}

func scanTelegramGroup(row rowScanner) (TelegramGroup, error) {
	var g TelegramGroup
	err := row.Scan(
		&g.ID,
		&g.ChatID,
		&g.Title,
		&g.Purpose,
		&g.Specialization,
		&g.IsActive,
		&g.CreatedAt,
	)
	return g, err
}

// Create inserts a technician profile. If in.Email and in.PasswordHash are supplied without in.UserID,
// it atomically provisions a new users row with role TECHNICIAN and links it to the technician profile
// inside a single transaction. When created without UserID (Telegram-only technician), onboarding_status
// starts at PENDING_LINK until redeemed via /start KODE_AKTIVASI.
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

	onboardingStatus := OnboardingPendingLink
	if !in.IsActive {
		onboardingStatus = OnboardingDisabled
	} else if in.UserID != nil && strings.TrimSpace(*in.UserID) != "" {
		onboardingStatus = OnboardingActive
	}

	t, err := scanTechnician(q.QueryRow(ctx, `
		INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING
			id,
			user_id,
			$6::text,
			full_name,
			COALESCE(specialization, ''),
			telegram_user_id,
			COALESCE(telegram_username, ''),
			telegram_private_chat_id,
			pending_after_report_id,
			false,
			link_code_expires_at,
			is_active,
			onboarding_status,
			created_at,
			updated_at
	`, in.UserID, strings.TrimSpace(in.FullName), in.Specialization, in.IsActive, onboardingStatus, userEmail))
	if err != nil {
		if database.IsUniqueViolation(err) {
			return Technician{}, ErrTechnicianAlreadyExists
		}
		if database.IsForeignKeyViolation(err) {
			return Technician{}, ErrUserNotFound
		}
		return Technician{}, fmt.Errorf("create technician: %w", err)
	}
	return t, nil
}

// GetByID retrieves a technician profile by technician UUID.
func (r *Repository) GetByID(ctx context.Context, id string) (Technician, error) {
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		SELECT `+technicianSelectCols+`
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.id = $1
	`, strings.TrimSpace(id)))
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
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		SELECT `+technicianSelectCols+`
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.user_id = $1
	`, strings.TrimSpace(userID)))
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("get technician by user id: %w", err)
	}
	return t, nil
}

// GetByTelegramUserID retrieves a technician profile by bound Telegram user ID.
func (r *Repository) GetByTelegramUserID(ctx context.Context, telegramUserID int64) (Technician, error) {
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		SELECT `+technicianSelectCols+`
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.telegram_user_id = $1
	`, telegramUserID))
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("get technician by telegram user id: %w", err)
	}
	return t, nil
}

// UpdateProfileName updates only the technician's full_name (safe for technician self-update).
func (r *Repository) UpdateProfileName(ctx context.Context, id string, fullName string) (Technician, error) {
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET full_name = $2,
		       updated_at = now()
		 WHERE t.id = $1
		RETURNING `+technicianReturningCols,
		strings.TrimSpace(id), strings.TrimSpace(fullName),
	))
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("update technician profile name: %w", err)
	}
	return t, nil
}

// SetActiveStatus enables or disables a technician account (admin-only operation).
// Enabling an unlinked Telegram technician keeps onboarding_status at PENDING_LINK until /start KODE succeeds.
func (r *Repository) SetActiveStatus(ctx context.Context, id string, isActive bool) (Technician, error) {
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET is_active = $2,
		       onboarding_status = CASE
		           WHEN NOT $2 THEN 'DISABLED'
		           WHEN t.telegram_user_id IS NOT NULL OR t.user_id IS NOT NULL THEN
		               CASE WHEN t.specialization IS NOT NULL THEN 'ACTIVE' ELSE 'PENDING_SPECIALIZATION' END
		           ELSE 'PENDING_LINK'
		       END,
		       updated_at = now()
		 WHERE t.id = $1
		RETURNING `+technicianReturningCols,
		strings.TrimSpace(id), isActive,
	))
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
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET full_name = $2,
		       specialization = $3,
		       is_active = $4,
		       onboarding_status = CASE
		           WHEN NOT $4 THEN 'DISABLED'
		           WHEN t.telegram_user_id IS NOT NULL OR t.user_id IS NOT NULL THEN 'ACTIVE'
		           ELSE 'PENDING_LINK'
		       END,
		       updated_at = now()
		 WHERE t.id = $1
		RETURNING `+technicianReturningCols,
		strings.TrimSpace(id), strings.TrimSpace(fullName), specialization, isActive,
	))
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrTechnicianNotFound
		}
		return Technician{}, fmt.Errorf("update technician admin fields: %w", err)
	}
	return t, nil
}

// Delete permanently removes a technician row if no reports, assignments, attachments, or status history reference it.
func (r *Repository) Delete(ctx context.Context, id string) error {
	tag, err := r.q.Exec(ctx, `DELETE FROM technicians WHERE id = $1`, strings.TrimSpace(id))
	if err != nil {
		if database.IsForeignKeyViolation(err) {
			return ErrTechnicianHasHistory
		}
		return fmt.Errorf("delete technician: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTechnicianNotFound
	}
	return nil
}

// SaveLinkCode stores the SHA-256 hash and expiration timestamp of a one-time Telegram activation code.
func (r *Repository) SaveLinkCode(ctx context.Context, id string, codeHash []byte, expiresAt time.Time) error {
	tag, err := r.q.Exec(ctx, `
		UPDATE technicians
		   SET link_code_hash = $2,
		       link_code_expires_at = $3,
		       updated_at = now()
		 WHERE id = $1
	`, strings.TrimSpace(id), codeHash, expiresAt)
	if err != nil {
		return fmt.Errorf("save technician link code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTechnicianNotFound
	}
	return nil
}

// RedeemLinkCode atomically validates a non-expired one-time link code hash, binds the Telegram
// user ID and private chat ID, transitions onboarding_status to ACTIVE, and clears the code hash
// so the activation code cannot be reused.
func (r *Repository) RedeemLinkCode(ctx context.Context, in RedeemLinkCodeInput) (Technician, error) {
	t, err := scanTechnician(r.q.QueryRow(ctx, `
		UPDATE technicians t
		   SET telegram_user_id = $2,
		       telegram_username = NULLIF($3, ''),
		       telegram_private_chat_id = $4,
		       onboarding_status = CASE
		           WHEN t.specialization IS NOT NULL THEN 'ACTIVE'
		           ELSE 'PENDING_SPECIALIZATION'
		       END,
		       link_code_hash = NULL,
		       link_code_expires_at = NULL,
		       updated_at = $5
		 WHERE t.link_code_hash = $1
		   AND t.link_code_expires_at > $5
		   AND t.is_active = true
		RETURNING `+technicianReturningCols,
		in.CodeHash, in.TelegramUserID, strings.TrimPrefix(strings.TrimSpace(in.TelegramUsername), "@"), in.TelegramPrivateChatID, in.Now,
	))
	if err != nil {
		if database.IsNotFound(err) {
			return Technician{}, ErrInvalidLinkCode
		}
		if database.IsUniqueViolation(err) {
			return Technician{}, ErrTelegramAlreadyLinked
		}
		return Technician{}, fmt.Errorf("redeem technician link code: %w", err)
	}
	return t, nil
}

// SetPendingAfterReport sets or clears technicians.pending_after_report_id in PostgreSQL
// so AFTER photo upload state survives worker restarts.
func (r *Repository) SetPendingAfterReport(ctx context.Context, technicianID string, reportID *string) error {
	var repParam any
	if reportID != nil && strings.TrimSpace(*reportID) != "" {
		repParam = strings.TrimSpace(*reportID)
	}
	tag, err := r.q.Exec(ctx, `
		UPDATE technicians
		   SET pending_after_report_id = $2,
		       updated_at = now()
		 WHERE id = $1
	`, strings.TrimSpace(technicianID), repParam)
	if err != nil {
		return fmt.Errorf("set pending after report: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTechnicianNotFound
	}
	return nil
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
		SELECT `+technicianSelectCols+`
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
		t, scanErr := scanTechnician(rows)
		if scanErr != nil {
			return nil, 0, fmt.Errorf("scan technician row: %w", scanErr)
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate technician rows: %w", err)
	}
	return list, total, nil
}

// ListActiveBySpecialization returns all active onboarded technicians matching the given specialization.
func (r *Repository) ListActiveBySpecialization(ctx context.Context, specialization string) ([]Technician, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+technicianSelectCols+`
		  FROM technicians t
		  LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.is_active = true
		   AND t.onboarding_status = 'ACTIVE'
		   AND t.specialization = $1
		 ORDER BY t.created_at ASC, t.id ASC
	`, strings.TrimSpace(specialization))
	if err != nil {
		return nil, fmt.Errorf("query active technicians by specialization: %w", err)
	}
	defer rows.Close()

	list := make([]Technician, 0)
	for rows.Next() {
		t, scanErr := scanTechnician(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan active technician: %w", scanErr)
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active technicians: %w", err)
	}
	return list, nil
}

const telegramGroupCols = `id, chat_id, title, purpose, specialization, is_active, created_at`

// ListTelegramGroups returns all registered Telegram groups ordered by active status, purpose, and creation time.
func (r *Repository) ListTelegramGroups(ctx context.Context) ([]TelegramGroup, error) {
	rows, err := r.q.Query(ctx, `
		SELECT `+telegramGroupCols+`
		  FROM telegram_groups
		 ORDER BY is_active DESC, purpose ASC, COALESCE(specialization, '') ASC, created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("list telegram groups: %w", err)
	}
	defer rows.Close()

	list := make([]TelegramGroup, 0)
	for rows.Next() {
		g, scanErr := scanTelegramGroup(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan telegram group: %w", scanErr)
		}
		list = append(list, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate telegram groups: %w", err)
	}
	return list, nil
}

// GetTelegramGroupByID fetches a Telegram group configuration by UUID.
func (r *Repository) GetTelegramGroupByID(ctx context.Context, id string) (TelegramGroup, error) {
	g, err := scanTelegramGroup(r.q.QueryRow(ctx, `
		SELECT `+telegramGroupCols+`
		  FROM telegram_groups
		 WHERE id = $1
	`, strings.TrimSpace(id)))
	if err != nil {
		if database.IsNotFound(err) {
			return TelegramGroup{}, ErrTelegramGroupNotFound
		}
		return TelegramGroup{}, fmt.Errorf("get telegram group by id: %w", err)
	}
	return g, nil
}

// GetTelegramGroupByChatID fetches a Telegram group configuration by Telegram chat_id.
func (r *Repository) GetTelegramGroupByChatID(ctx context.Context, chatID int64) (TelegramGroup, error) {
	g, err := scanTelegramGroup(r.q.QueryRow(ctx, `
		SELECT `+telegramGroupCols+`
		  FROM telegram_groups
		 WHERE chat_id = $1
	`, chatID))
	if err != nil {
		if database.IsNotFound(err) {
			return TelegramGroup{}, ErrTelegramGroupNotFound
		}
		return TelegramGroup{}, fmt.Errorf("get telegram group by chat_id: %w", err)
	}
	return g, nil
}

// GetActiveTelegramGroupForSpecialization returns the active TECHNICIAN_GROUP for CLASSROOM or PUBLIC_INFRASTRUCTURE.
func (r *Repository) GetActiveTelegramGroupForSpecialization(ctx context.Context, specialization string) (TelegramGroup, error) {
	g, err := scanTelegramGroup(r.q.QueryRow(ctx, `
		SELECT `+telegramGroupCols+`
		  FROM telegram_groups
		 WHERE is_active = true
		   AND purpose = 'TECHNICIAN_GROUP'
		   AND specialization = $1
	`, strings.TrimSpace(specialization)))
	if err != nil {
		if database.IsNotFound(err) {
			return TelegramGroup{}, ErrTelegramGroupNotFound
		}
		return TelegramGroup{}, fmt.Errorf("get active telegram group for specialization: %w", err)
	}
	return g, nil
}

// GetActiveTelegramGroupByPurpose returns the active non-technician group (ADMIN_ALERT or ESCALATION).
func (r *Repository) GetActiveTelegramGroupByPurpose(ctx context.Context, purpose string) (TelegramGroup, error) {
	g, err := scanTelegramGroup(r.q.QueryRow(ctx, `
		SELECT `+telegramGroupCols+`
		  FROM telegram_groups
		 WHERE is_active = true
		   AND purpose = $1
	`, strings.TrimSpace(purpose)))
	if err != nil {
		if database.IsNotFound(err) {
			return TelegramGroup{}, ErrTelegramGroupNotFound
		}
		return TelegramGroup{}, fmt.Errorf("get active telegram group by purpose: %w", err)
	}
	return g, nil
}

// UpsertTelegramGroup atomically registers or updates a Telegram group by chat_id.
// When in.IsActive is true, any previous active row occupying the same purpose/specialization slot is deactivated first.
func (r *Repository) UpsertTelegramGroup(ctx context.Context, in UpsertTelegramGroupRecord) (TelegramGroup, error) {
	txBeginner, ok := r.q.(interface {
		BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
	})
	if !ok {
		return upsertTelegramGroupWithQuerier(ctx, r.q, in)
	}
	tx, err := txBeginner.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return TelegramGroup{}, fmt.Errorf("begin upsert telegram group tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()
	g, err := upsertTelegramGroupWithQuerier(ctx, tx, in)
	if err != nil {
		return TelegramGroup{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TelegramGroup{}, fmt.Errorf("commit upsert telegram group tx: %w", err)
	}
	return g, nil
}

func upsertTelegramGroupWithQuerier(ctx context.Context, q database.Querier, in UpsertTelegramGroupRecord) (TelegramGroup, error) {
	if in.IsActive {
		if in.Purpose == GroupPurposeTechnician && in.Specialization != nil {
			if _, err := q.Exec(ctx, `
				UPDATE telegram_groups
				   SET is_active = false
				 WHERE is_active = true
				   AND purpose = 'TECHNICIAN_GROUP'
				   AND specialization = $1
				   AND chat_id <> $2
			`, *in.Specialization, in.ChatID); err != nil {
				return TelegramGroup{}, fmt.Errorf("deactivate previous active specialization group: %w", err)
			}
		} else {
			if _, err := q.Exec(ctx, `
				UPDATE telegram_groups
				   SET is_active = false
				 WHERE is_active = true
				   AND purpose = $1
				   AND chat_id <> $2
			`, in.Purpose, in.ChatID); err != nil {
				return TelegramGroup{}, fmt.Errorf("deactivate previous active purpose group: %w", err)
			}
		}
	}

	g, err := scanTelegramGroup(q.QueryRow(ctx, `
		INSERT INTO telegram_groups (chat_id, title, purpose, specialization, is_active)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (chat_id) DO UPDATE
		   SET title = EXCLUDED.title,
		       purpose = EXCLUDED.purpose,
		       specialization = EXCLUDED.specialization,
		       is_active = EXCLUDED.is_active
		RETURNING `+telegramGroupCols,
		in.ChatID, strings.TrimSpace(in.Title), in.Purpose, in.Specialization, in.IsActive,
	))
	if err != nil {
		if database.IsUniqueViolation(err) {
			return TelegramGroup{}, ErrTelegramGroupConflict
		}
		return TelegramGroup{}, fmt.Errorf("upsert telegram group: %w", err)
	}
	return g, nil
}

// UpdateTelegramGroup updates title, chat_id, and/or is_active of an existing Telegram group row.
func (r *Repository) UpdateTelegramGroup(ctx context.Context, id string, title string, chatID int64, isActive bool) (TelegramGroup, error) {
	txBeginner, ok := r.q.(interface {
		BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
	})
	if !ok {
		return updateTelegramGroupWithQuerier(ctx, r.q, id, title, chatID, isActive)
	}
	tx, err := txBeginner.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return TelegramGroup{}, fmt.Errorf("begin update telegram group tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()
	g, err := updateTelegramGroupWithQuerier(ctx, tx, id, title, chatID, isActive)
	if err != nil {
		return TelegramGroup{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TelegramGroup{}, fmt.Errorf("commit update telegram group tx: %w", err)
	}
	return g, nil
}

func updateTelegramGroupWithQuerier(ctx context.Context, q database.Querier, id string, title string, chatID int64, isActive bool) (TelegramGroup, error) {
	current, err := scanTelegramGroup(q.QueryRow(ctx, `
		SELECT `+telegramGroupCols+`
		  FROM telegram_groups
		 WHERE id = $1
		 FOR UPDATE
	`, strings.TrimSpace(id)))
	if err != nil {
		if database.IsNotFound(err) {
			return TelegramGroup{}, ErrTelegramGroupNotFound
		}
		return TelegramGroup{}, fmt.Errorf("lock telegram group for update: %w", err)
	}

	if isActive {
		if current.Purpose == GroupPurposeTechnician && current.Specialization != nil {
			if _, err := q.Exec(ctx, `
				UPDATE telegram_groups
				   SET is_active = false
				 WHERE is_active = true
				   AND purpose = 'TECHNICIAN_GROUP'
				   AND specialization = $1
				   AND id <> $2
			`, *current.Specialization, current.ID); err != nil {
				return TelegramGroup{}, fmt.Errorf("deactivate sibling specialization group: %w", err)
			}
		} else {
			if _, err := q.Exec(ctx, `
				UPDATE telegram_groups
				   SET is_active = false
				 WHERE is_active = true
				   AND purpose = $1
				   AND id <> $2
			`, current.Purpose, current.ID); err != nil {
				return TelegramGroup{}, fmt.Errorf("deactivate sibling purpose group: %w", err)
			}
		}
	}

	g, err := scanTelegramGroup(q.QueryRow(ctx, `
		UPDATE telegram_groups
		   SET title = $2,
		       chat_id = $3,
		       is_active = $4
		 WHERE id = $1
		RETURNING `+telegramGroupCols,
		current.ID, strings.TrimSpace(title), chatID, isActive,
	))
	if err != nil {
		if database.IsUniqueViolation(err) {
			return TelegramGroup{}, ErrTelegramGroupConflict
		}
		return TelegramGroup{}, fmt.Errorf("update telegram group: %w", err)
	}
	return g, nil
}
