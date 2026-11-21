package technician

import (
	"errors"
	"strings"
	"time"

	"ilapor/backend/internal/platform/httpx"
)

// Specializations supported for campus facility technicians.
const (
	SpecializationClassroom            = "CLASSROOM"
	SpecializationPublicInfrastructure = "PUBLIC_INFRASTRUCTURE"
)

// Onboarding statuses persisted in the technicians table.
const (
	OnboardingPendingLink           = "PENDING_LINK"
	OnboardingPendingSpecialization = "PENDING_SPECIALIZATION"
	OnboardingActive                = "ACTIVE"
	OnboardingDisabled              = "DISABLED"
)

var (
	// ErrTechnicianNotFound indicates no technician profile matched the requested ID or user ID.
	ErrTechnicianNotFound = errors.New("technician not found")

	// ErrTechnicianAlreadyExists indicates the user already has a technician profile.
	ErrTechnicianAlreadyExists = errors.New("technician profile already exists for this user")

	// ErrInvalidSpecialization indicates a specialization outside CLASSROOM and PUBLIC_INFRASTRUCTURE.
	ErrInvalidSpecialization = errors.New("invalid technician specialization")

	// ErrInvalidUserRoleForTechnician indicates an attempt to link a technician profile to a user whose role is not TECHNICIAN.
	ErrInvalidUserRoleForTechnician = errors.New("user does not have TECHNICIAN role")

	// ErrUserNotFound indicates the target user_id does not exist in the users table.
	ErrUserNotFound = errors.New("target user not found")

	// ErrTechnicianInactive indicates the technician account is disabled/inactive.
	ErrTechnicianInactive = errors.New("technician is inactive")

	// ErrForbiddenSelfModification indicates a technician attempted to modify restricted fields (specialization or is_active).
	ErrForbiddenSelfModification = errors.New("technician is not allowed to modify specialization or active status")
)

// ValidationError carries structured field validation errors for 400 VALIDATION_ERROR responses.
type ValidationError struct {
	Fields []httpx.FieldError
}

func (e *ValidationError) Error() string {
	return "technician validation failed"
}

// Technician represents a campus facility technician profile.
type Technician struct {
	ID               string    `json:"id"`
	UserID           *string   `json:"user_id,omitempty"`
	Email            string    `json:"email,omitempty"`
	FullName         string    `json:"full_name"`
	Specialization   string    `json:"specialization"`
	IsActive         bool      `json:"is_active"`
	OnboardingStatus string    `json:"onboarding_status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// IsValidSpecialization reports whether spec is a supported technician specialization.
func IsValidSpecialization(spec string) bool {
	switch strings.TrimSpace(spec) {
	case SpecializationClassroom, SpecializationPublicInfrastructure:
		return true
	default:
		return false
	}
}

// IsEligibleFor reports whether the technician is active and matches the required location category.
func (t Technician) IsEligibleFor(category string) bool {
	return t.IsActive && IsValidSpecialization(t.Specialization) && t.Specialization == strings.TrimSpace(category)
}

// CreateRecord holds validated parameters for inserting a technician row.
// When Email and PasswordHash are provided without UserID, Repository.Create atomically provisions
// a new users row with role TECHNICIAN inside a transaction and links it to the technician profile.
type CreateRecord struct {
	UserID         *string
	Email          string
	PasswordHash   string
	FullName       string
	Specialization string
	IsActive       bool
}

// ListFilter defines pagination and optional filtering for listing technicians.
type ListFilter struct {
	Specialization string
	IsActive       *bool
	Page           int
	PageSize       int
}
