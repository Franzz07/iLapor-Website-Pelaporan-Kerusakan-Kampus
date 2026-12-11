package technician

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/httpx"
)

const (
	defaultLinkCodeTTL = 24 * time.Hour
	// Unambiguous 32-char alphabet (no 0/O/1/I) for human-friendly one-time codes.
	linkCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// AdminCreateInput defines the payload for an administrator creating a technician profile.
// If Email and Password are provided (without UserID), CreateByAdmin atomically provisions
// a new users account with role TECHNICIAN and links it to the created technician profile.
type AdminCreateInput struct {
	UserID         *string
	Email          *string
	Password       *string
	FullName       string
	Specialization string
	IsActive       *bool
}

// AdminUpdateInput defines the payload for an administrator updating a technician profile.
type AdminUpdateInput struct {
	FullName       *string
	Specialization *string
	IsActive       *bool
}

// SelfUpdateInput defines the payload for a technician updating their own profile.
// AttemptedSpecialization and AttemptedIsActive are captured solely to detect and reject
// unauthorized privilege/specialization self-modification attempts with 403 FORBIDDEN.
type SelfUpdateInput struct {
	FullName                string
	AttemptedSpecialization *string
	AttemptedIsActive       *bool
}

// AdminUpsertGroupInput defines the payload for registering or updating a Telegram group slot.
type AdminUpsertGroupInput struct {
	ChatID         int64
	Title          string
	Purpose        string
	Specialization *string
	IsActive       *bool
}

// AdminUpdateGroupInput defines the payload for updating an existing Telegram group row.
type AdminUpdateGroupInput struct {
	Title    *string
	ChatID   *int64
	IsActive *bool
}

// Service implements technician business rules, one-time Telegram activation, and group configuration.
type Service struct {
	store       Store
	clk         clock.Clock
	linkCodeTTL time.Duration
}

// NewService constructs a Technician service with safe defaults.
func NewService(store Store) *Service {
	return &Service{
		store:       store,
		clk:         clock.RealClock{},
		linkCodeTTL: defaultLinkCodeTTL,
	}
}

// WithClock overrides the clock used for activation code expiration checks.
func (s *Service) WithClock(clk clock.Clock) *Service {
	if clk != nil {
		s.clk = clk
	}
	return s
}

// WithLinkCodeTTL overrides the expiration duration for generated activation codes.
func (s *Service) WithLinkCodeTTL(ttl time.Duration) *Service {
	if ttl > 0 {
		s.linkCodeTTL = ttl
	}
	return s
}

// CreateByAdmin validates and creates a new technician profile.
func (s *Service) CreateByAdmin(ctx context.Context, in AdminCreateInput) (Technician, error) {
	fullName := strings.TrimSpace(in.FullName)
	spec := strings.TrimSpace(in.Specialization)

	var userID *string
	if in.UserID != nil && strings.TrimSpace(*in.UserID) != "" {
		trimmedID := strings.TrimSpace(*in.UserID)
		userID = &trimmedID
	}

	rawEmail := ""
	if in.Email != nil {
		rawEmail = strings.ToLower(strings.TrimSpace(*in.Email))
	}
	rawPassword := ""
	if in.Password != nil {
		rawPassword = *in.Password
	}

	var errs []httpx.FieldError
	if len(fullName) < 1 || len(fullName) > 120 {
		errs = append(errs, httpx.FieldError{
			Field:   "full_name",
			Message: "nama lengkap teknisi wajib diisi (1-120 karakter)",
		})
	}
	if !IsValidSpecialization(spec) {
		errs = append(errs, httpx.FieldError{
			Field:   "specialization",
			Message: "spesialisasi harus CLASSROOM atau PUBLIC_INFRASTRUCTURE",
		})
	}
	if userID != nil && (rawEmail != "" || rawPassword != "") {
		errs = append(errs, httpx.FieldError{
			Field:   "user_id",
			Message: "gunakan salah satu: user_id (user TECHNICIAN yang sudah ada) atau email+password (buat akun web teknisi baru)",
		})
	}
	if userID == nil && (rawEmail != "" || rawPassword != "") {
		if !isValidTechnicianEmail(rawEmail) {
			errs = append(errs, httpx.FieldError{
				Field:   "email",
				Message: "format email akun teknisi tidak valid",
			})
		}
		if len(rawPassword) < 8 || len(rawPassword) > 72 {
			errs = append(errs, httpx.FieldError{
				Field:   "password",
				Message: "password akun teknisi harus terdiri dari 8 hingga 72 karakter",
			})
		}
	}
	if len(errs) > 0 {
		return Technician{}, &ValidationError{Fields: errs}
	}

	var passwordHash string
	if rawEmail != "" && rawPassword != "" {
		hashBytes, err := bcrypt.GenerateFromPassword([]byte(rawPassword), auth.BcryptCost)
		if err != nil {
			return Technician{}, fmt.Errorf("hash technician password: %w", err)
		}
		passwordHash = string(hashBytes)
	}

	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	return s.store.Create(ctx, CreateRecord{
		UserID:         userID,
		Email:          rawEmail,
		PasswordHash:   passwordHash,
		FullName:       fullName,
		Specialization: spec,
		IsActive:       isActive,
	})
}

func isValidTechnicianEmail(email string) bool {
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

// GetByID retrieves a technician profile by technician ID.
func (s *Service) GetByID(ctx context.Context, id string) (Technician, error) {
	if strings.TrimSpace(id) == "" {
		return Technician{}, ErrTechnicianNotFound
	}
	return s.store.GetByID(ctx, id)
}

// GetByUserID retrieves a technician profile by user ID.
func (s *Service) GetByUserID(ctx context.Context, userID string) (Technician, error) {
	if strings.TrimSpace(userID) == "" {
		return Technician{}, ErrTechnicianNotFound
	}
	return s.store.GetByUserID(ctx, userID)
}

// GetByTelegramUserID retrieves a technician profile by Telegram user ID.
func (s *Service) GetByTelegramUserID(ctx context.Context, telegramUserID int64) (Technician, error) {
	if telegramUserID <= 0 {
		return Technician{}, ErrTechnicianNotFound
	}
	return s.store.GetByTelegramUserID(ctx, telegramUserID)
}

// GenerateLinkCode issues a cryptographically random single-use Telegram activation code (e.g. K7Q-4MZ-P2),
// stores only its SHA-256 hash and expiry in PostgreSQL, and returns the plaintext code once ([D-11]).
func (s *Service) GenerateLinkCode(ctx context.Context, technicianID string) (LinkCodeIssue, error) {
	tech, err := s.GetByID(ctx, technicianID)
	if err != nil {
		return LinkCodeIssue{}, err
	}
	if !tech.IsActive {
		return LinkCodeIssue{}, ErrTechnicianInactive
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return LinkCodeIssue{}, fmt.Errorf("generate link code entropy: %w", err)
	}
	var rawChars [8]byte
	for i, b := range rnd {
		rawChars[i] = linkCodeAlphabet[int(b)%len(linkCodeAlphabet)]
	}
	formattedCode := fmt.Sprintf("%s-%s-%s", string(rawChars[0:3]), string(rawChars[3:6]), string(rawChars[6:8]))
	hash := HashLinkCode(formattedCode)
	expiresAt := s.clk.Now().UTC().Add(s.linkCodeTTL)

	if err := s.store.SaveLinkCode(ctx, tech.ID, hash, expiresAt); err != nil {
		return LinkCodeIssue{}, err
	}

	return LinkCodeIssue{
		TechnicianID: tech.ID,
		Code:         formattedCode,
		ExpiresAt:    expiresAt,
		Instruction:  fmt.Sprintf("Teknisi mengirim /start %s ke bot iLapor secara pribadi (DM).", formattedCode),
	}, nil
}

// RedeemLinkCode validates and consumes a one-time activation code sent by a technician via Telegram DM.
func (s *Service) RedeemLinkCode(ctx context.Context, rawCode string, telegramUserID int64, telegramUsername string, privateChatID int64) (Technician, error) {
	normalized := NormalizeLinkCode(rawCode)
	if len(normalized) < 6 || len(normalized) > 32 || telegramUserID <= 0 || privateChatID <= 0 {
		return Technician{}, ErrInvalidLinkCode
	}
	hash := HashLinkCode(normalized)
	return s.store.RedeemLinkCode(ctx, RedeemLinkCodeInput{
		CodeHash:              hash,
		TelegramUserID:        telegramUserID,
		TelegramUsername:      telegramUsername,
		TelegramPrivateChatID: privateChatID,
		Now:                   s.clk.Now().UTC(),
	})
}

// NormalizeLinkCode strips hyphens and whitespace and uppercases a link code before SHA-256 hashing.
func NormalizeLinkCode(raw string) string {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(upper))
	for i := 0; i < len(upper); i++ {
		ch := upper[i]
		if ch == '-' || ch == ' ' || ch == '_' {
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// HashLinkCode returns the 32-byte SHA-256 digest of a normalized activation code.
func HashLinkCode(raw string) []byte {
	sum := sha256.Sum256([]byte(NormalizeLinkCode(raw)))
	return sum[:]
}

// SetPendingAfterReport sets or clears the pending AFTER photo report UUID for a technician.
func (s *Service) SetPendingAfterReport(ctx context.Context, technicianID string, reportID *string) error {
	if strings.TrimSpace(technicianID) == "" {
		return ErrTechnicianNotFound
	}
	return s.store.SetPendingAfterReport(ctx, technicianID, reportID)
}

// UpdateOwnProfile allows a technician to update only their own allowed profile fields (full_name).
func (s *Service) UpdateOwnProfile(ctx context.Context, callerUserID string, in SelfUpdateInput) (Technician, error) {
	if in.AttemptedSpecialization != nil || in.AttemptedIsActive != nil {
		return Technician{}, ErrForbiddenSelfModification
	}

	fullName := strings.TrimSpace(in.FullName)
	if len(fullName) < 1 || len(fullName) > 120 {
		return Technician{}, &ValidationError{
			Fields: []httpx.FieldError{
				{Field: "full_name", Message: "nama lengkap wajib diisi (1-120 karakter)"},
			},
		}
	}

	current, err := s.store.GetByUserID(ctx, callerUserID)
	if err != nil {
		return Technician{}, err
	}

	return s.store.UpdateProfileName(ctx, current.ID, fullName)
}

// SetActiveByAdmin activates or deactivates a technician account.
func (s *Service) SetActiveByAdmin(ctx context.Context, id string, isActive bool) (Technician, error) {
	if strings.TrimSpace(id) == "" {
		return Technician{}, ErrTechnicianNotFound
	}
	return s.store.SetActiveStatus(ctx, id, isActive)
}

// DeleteByAdmin permanently removes an unused technician profile.
// Returns ErrTechnicianHasHistory when the technician already has report assignments or audit records.
func (s *Service) DeleteByAdmin(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return ErrTechnicianNotFound
	}
	return s.store.Delete(ctx, id)
}

// UpdateByAdmin updates a technician's name, specialization, and/or active status.
func (s *Service) UpdateByAdmin(ctx context.Context, id string, in AdminUpdateInput) (Technician, error) {
	current, err := s.store.GetByID(ctx, id)
	if err != nil {
		return Technician{}, err
	}

	fullName := current.FullName
	if in.FullName != nil {
		fullName = strings.TrimSpace(*in.FullName)
	}
	spec := current.Specialization
	if in.Specialization != nil {
		spec = strings.TrimSpace(*in.Specialization)
	}
	isActive := current.IsActive
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	var errs []httpx.FieldError
	if len(fullName) < 1 || len(fullName) > 120 {
		errs = append(errs, httpx.FieldError{
			Field:   "full_name",
			Message: "nama lengkap teknisi wajib diisi (1-120 karakter)",
		})
	}
	if !IsValidSpecialization(spec) {
		errs = append(errs, httpx.FieldError{
			Field:   "specialization",
			Message: "spesialisasi harus CLASSROOM atau PUBLIC_INFRASTRUCTURE",
		})
	}
	if len(errs) > 0 {
		return Technician{}, &ValidationError{Fields: errs}
	}

	return s.store.UpdateAdminFields(ctx, current.ID, fullName, spec, isActive)
}

// List returns a paginated list of technicians.
func (s *Service) List(ctx context.Context, filter ListFilter) ([]Technician, int, error) {
	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.PageSize <= 0 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}
	if strings.TrimSpace(filter.Specialization) != "" && !IsValidSpecialization(filter.Specialization) {
		return nil, 0, &ValidationError{
			Fields: []httpx.FieldError{
				{Field: "specialization", Message: "filter spesialisasi harus CLASSROOM atau PUBLIC_INFRASTRUCTURE"},
			},
		}
	}
	return s.store.List(ctx, filter)
}

// ListActiveBySpecialization returns active eligible technicians for the specified category.
func (s *Service) ListActiveBySpecialization(ctx context.Context, specialization string) ([]Technician, error) {
	spec := strings.TrimSpace(specialization)
	if !IsValidSpecialization(spec) {
		return nil, ErrInvalidSpecialization
	}
	return s.store.ListActiveBySpecialization(ctx, spec)
}

// ValidateActiveTechnician verifies that the technician exists and is active & onboarded.
func (s *Service) ValidateActiveTechnician(ctx context.Context, technicianID string) (Technician, error) {
	t, err := s.store.GetByID(ctx, technicianID)
	if err != nil {
		return Technician{}, err
	}
	if !t.IsActive || t.OnboardingStatus != OnboardingActive {
		return Technician{}, ErrTechnicianInactive
	}
	return t, nil
}

// ValidateSpecializationMatch verifies that the technician is active and eligible for category.
func (s *Service) ValidateSpecializationMatch(ctx context.Context, technicianID string, category string) (Technician, error) {
	t, err := s.ValidateActiveTechnician(ctx, technicianID)
	if err != nil {
		return Technician{}, err
	}
	if !IsValidSpecialization(category) || !t.IsEligibleFor(category) {
		return Technician{}, ErrInvalidSpecialization
	}
	return t, nil
}

// ListTelegramGroups returns all configured Telegram groups.
func (s *Service) ListTelegramGroups(ctx context.Context) ([]TelegramGroup, error) {
	return s.store.ListTelegramGroups(ctx)
}

// GetTelegramGroupByChatID returns a registered Telegram group matching chatID, or ErrTelegramGroupNotFound.
func (s *Service) GetTelegramGroupByChatID(ctx context.Context, chatID int64) (TelegramGroup, error) {
	if chatID == 0 {
		return TelegramGroup{}, ErrTelegramGroupNotFound
	}
	return s.store.GetTelegramGroupByChatID(ctx, chatID)
}

// GetActiveTelegramGroupForSpecialization returns the active TECHNICIAN_GROUP for the given category.
func (s *Service) GetActiveTelegramGroupForSpecialization(ctx context.Context, specialization string) (TelegramGroup, error) {
	spec := strings.TrimSpace(specialization)
	if !IsValidSpecialization(spec) {
		return TelegramGroup{}, ErrInvalidSpecialization
	}
	return s.store.GetActiveTelegramGroupForSpecialization(ctx, spec)
}

// GetActiveTelegramGroupByPurpose returns the active group for ADMIN_ALERT or ESCALATION.
func (s *Service) GetActiveTelegramGroupByPurpose(ctx context.Context, purpose string) (TelegramGroup, error) {
	p := strings.TrimSpace(purpose)
	if !IsValidGroupPurpose(p) {
		return TelegramGroup{}, ErrTelegramGroupNotFound
	}
	return s.store.GetActiveTelegramGroupByPurpose(ctx, p)
}

// UpsertTelegramGroupByAdmin validates and upserts a Telegram group configuration ([D-12]).
func (s *Service) UpsertTelegramGroupByAdmin(ctx context.Context, in AdminUpsertGroupInput) (TelegramGroup, error) {
	title := strings.TrimSpace(in.Title)
	purpose := strings.TrimSpace(in.Purpose)

	var specPtr *string
	if in.Specialization != nil && strings.TrimSpace(*in.Specialization) != "" {
		sp := strings.TrimSpace(*in.Specialization)
		specPtr = &sp
	}

	var errs []httpx.FieldError
	if in.ChatID == 0 {
		errs = append(errs, httpx.FieldError{
			Field:   "chat_id",
			Message: "chat_id grup Telegram wajib diisi (angka negatif untuk grup/supergroup)",
		})
	}
	if len(title) < 1 || len(title) > 200 {
		errs = append(errs, httpx.FieldError{
			Field:   "title",
			Message: "nama grup wajib diisi (1-200 karakter)",
		})
	}
	if !IsValidGroupPurpose(purpose) {
		errs = append(errs, httpx.FieldError{
			Field:   "purpose",
			Message: "purpose harus TECHNICIAN_GROUP, ADMIN_ALERT, atau ESCALATION",
		})
	} else if purpose == GroupPurposeTechnician {
		if specPtr == nil || !IsValidSpecialization(*specPtr) {
			errs = append(errs, httpx.FieldError{
				Field:   "specialization",
				Message: "spesialisasi wajib diisi CLASSROOM atau PUBLIC_INFRASTRUCTURE untuk TECHNICIAN_GROUP",
			})
		}
	} else if specPtr != nil {
		errs = append(errs, httpx.FieldError{
			Field:   "specialization",
			Message: "spesialisasi harus dikosongkan untuk grup ADMIN_ALERT atau ESCALATION",
		})
	}

	if len(errs) > 0 {
		return TelegramGroup{}, &ValidationError{Fields: errs}
	}

	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	return s.store.UpsertTelegramGroup(ctx, UpsertTelegramGroupRecord{
		ChatID:         in.ChatID,
		Title:          title,
		Purpose:        purpose,
		Specialization: specPtr,
		IsActive:       isActive,
	})
}

// UpdateTelegramGroupByAdmin validates and updates an existing Telegram group row.
func (s *Service) UpdateTelegramGroupByAdmin(ctx context.Context, id string, in AdminUpdateGroupInput) (TelegramGroup, error) {
	if strings.TrimSpace(id) == "" {
		return TelegramGroup{}, ErrTelegramGroupNotFound
	}
	current, err := s.store.GetTelegramGroupByID(ctx, id)
	if err != nil {
		return TelegramGroup{}, err
	}

	title := current.Title
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	chatID := current.ChatID
	if in.ChatID != nil {
		chatID = *in.ChatID
	}
	isActive := current.IsActive
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	var errs []httpx.FieldError
	if len(title) < 1 || len(title) > 200 {
		errs = append(errs, httpx.FieldError{
			Field:   "title",
			Message: "nama grup wajib diisi (1-200 karakter)",
		})
	}
	if chatID == 0 {
		errs = append(errs, httpx.FieldError{
			Field:   "chat_id",
			Message: "chat_id grup Telegram tidak boleh 0",
		})
	}
	if len(errs) > 0 {
		return TelegramGroup{}, &ValidationError{Fields: errs}
	}

	return s.store.UpdateTelegramGroup(ctx, current.ID, title, chatID, isActive)
}
