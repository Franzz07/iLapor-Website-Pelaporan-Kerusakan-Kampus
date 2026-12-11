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

// Telegram group purposes persisted in telegram_groups.purpose.
const (
	GroupPurposeTechnician = "TECHNICIAN_GROUP"
	GroupPurposeEscalation = "ESCALATION"
	GroupPurposeAdminAlert = "ADMIN_ALERT"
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

	// ErrInvalidLinkCode indicates a technician activation code is unknown, expired, or already used.
	ErrInvalidLinkCode = errors.New("invalid or expired technician link code")

	// ErrTelegramAlreadyLinked indicates the Telegram user ID is already bound to another technician profile.
	ErrTelegramAlreadyLinked = errors.New("telegram account is already linked to another technician")

	// ErrTelegramGroupNotFound indicates no telegram_groups row matched the lookup criteria.
	ErrTelegramGroupNotFound = errors.New("telegram group not found")

	// ErrTelegramGroupConflict indicates a duplicate chat_id or active purpose/specialization conflict.
	ErrTelegramGroupConflict = errors.New("telegram group chat_id conflict")

	// ErrTechnicianHasHistory indicates a technician cannot be permanently deleted due to existing report history.
	ErrTechnicianHasHistory = errors.New("technician cannot be deleted because they have report history")
)

// ValidationError carries structured field validation errors for 400 VALIDATION_ERROR responses.
type ValidationError struct {
	Fields []httpx.FieldError
}

func (e *ValidationError) Error() string {
	return "technician validation failed"
}

// Technician represents a campus facility technician profile.
// Raw link_code_hash is never included in this model or serialized to JSON.
type Technician struct {
	ID                    string     `json:"id"`
	UserID                *string    `json:"user_id,omitempty"`
	Email                 string     `json:"email,omitempty"`
	FullName              string     `json:"full_name"`
	Specialization        string     `json:"specialization"`
	TelegramUserID        *int64     `json:"telegram_user_id,omitempty"`
	TelegramUsername      string     `json:"telegram_username,omitempty"`
	TelegramPrivateChatID *int64     `json:"telegram_private_chat_id,omitempty"`
	PendingAfterReportID  *string    `json:"-"`
	HasActiveLinkCode     bool       `json:"has_active_link_code"`
	LinkCodeExpiresAt     *time.Time `json:"link_code_expires_at,omitempty"`
	IsActive              bool       `json:"is_active"`
	OnboardingStatus      string     `json:"onboarding_status"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// LinkCodeIssue contains a newly issued single-use activation code returned once to an administrator.
type LinkCodeIssue struct {
	TechnicianID string    `json:"technician_id"`
	Code         string    `json:"code"`
	ExpiresAt    time.Time `json:"expires_at"`
	Instruction  string    `json:"instruction"`
}

// RedeemLinkCodeInput holds hashed activation parameters for binding a Telegram identity to a technician.
type RedeemLinkCodeInput struct {
	CodeHash              []byte
	TelegramUserID        int64
	TelegramUsername      string
	TelegramPrivateChatID int64
	Now                   time.Time
}

// TelegramGroup represents a row in the telegram_groups table ([D-12]).
type TelegramGroup struct {
	ID             string    `json:"id"`
	ChatID         int64     `json:"chat_id"`
	Title          string    `json:"title"`
	Purpose        string    `json:"purpose"`
	Specialization *string   `json:"specialization,omitempty"`
	IsActive       bool      `json:"is_active"`
	CreatedAt      time.Time `json:"created_at"`
}

// UpsertTelegramGroupRecord holds validated parameters for registering or updating a Telegram group slot.
type UpsertTelegramGroupRecord struct {
	ChatID         int64
	Title          string
	Purpose        string
	Specialization *string
	IsActive       bool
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

// IsValidGroupPurpose reports whether purpose is a supported telegram_groups.purpose value.
func IsValidGroupPurpose(purpose string) bool {
	switch strings.TrimSpace(purpose) {
	case GroupPurposeTechnician, GroupPurposeEscalation, GroupPurposeAdminAlert:
		return true
	default:
		return false
	}
}

// IsEligibleFor reports whether the technician is active, onboarded, and matches the required location category.
func (t Technician) IsEligibleFor(category string) bool {
	return t.IsActive &&
		t.OnboardingStatus == OnboardingActive &&
		IsValidSpecialization(t.Specialization) &&
		t.Specialization == strings.TrimSpace(category)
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
