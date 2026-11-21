package technician

import (
	"context"
	"fmt"
	"net/mail"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/httpx"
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

// Service implements technician business rules and validation.
type Service struct {
	store Store
}

// NewService constructs a Technician service.
func NewService(store Store) *Service {
	return &Service{store: store}
}

// CreateByAdmin validates and creates a new technician profile.
// If Email and Password are supplied without UserID, it hashes the password with bcrypt cost 12
// and provisions the linked TECHNICIAN user account atomically inside the repository transaction.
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
			Message: "nama lengkap teknisi wajib diisi (1–120 karakter)",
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

// UpdateOwnProfile allows a technician to update only their own allowed profile fields (full_name).
// It explicitly rejects attempts to modify specialization or is_active with ErrForbiddenSelfModification.
func (s *Service) UpdateOwnProfile(ctx context.Context, callerUserID string, in SelfUpdateInput) (Technician, error) {
	if in.AttemptedSpecialization != nil || in.AttemptedIsActive != nil {
		return Technician{}, ErrForbiddenSelfModification
	}

	fullName := strings.TrimSpace(in.FullName)
	if len(fullName) < 1 || len(fullName) > 120 {
		return Technician{}, &ValidationError{
			Fields: []httpx.FieldError{
				{Field: "full_name", Message: "nama lengkap wajib diisi (1–120 karakter)"},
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
			Message: "nama lengkap teknisi wajib diisi (1–120 karakter)",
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

// ValidateActiveTechnician verifies that the technician exists and is active.
func (s *Service) ValidateActiveTechnician(ctx context.Context, technicianID string) (Technician, error) {
	t, err := s.store.GetByID(ctx, technicianID)
	if err != nil {
		return Technician{}, err
	}
	if !t.IsActive {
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
