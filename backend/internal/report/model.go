package report

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/platform/httpx"
)

// Report workflow statuses persisted in reports.status.
const (
	StatusSubmitted   = "SUBMITTED"
	StatusNeedsReview = "NEEDS_REVIEW"
	StatusDispatched  = "DISPATCHED"
	StatusAssigned    = "ASSIGNED"
	StatusInProgress  = "IN_PROGRESS"
	StatusCompleted   = "COMPLETED"
	StatusRejected    = "REJECTED"
)

// AI analysis statuses persisted in reports.ai_status.
const (
	AIStatusPending    = "PENDING"
	AIStatusProcessing = "PROCESSING"
	AIStatusCompleted  = "COMPLETED"
	AIStatusFailed     = "FAILED"
	AIStatusSkipped    = "SKIPPED"
)

// Location categories supported by the system.
const (
	CategoryClassroom            = "CLASSROOM"
	CategoryPublicInfrastructure = "PUBLIC_INFRASTRUCTURE"
)

// Classification sources persisted in reports.category_source and reports.priority_source.
const (
	SourceAI    = "AI"
	SourceAdmin = "ADMIN"
)

// Actor types persisted in report_status_history.actor_type.
const (
	ActorReporter   = "REPORTER"
	ActorAdmin      = "ADMIN"
	ActorTechnician = "TECHNICIAN"
	ActorSystem     = "SYSTEM"
)

// Assignment channels persisted in report_assignments.via.
const (
	ViaTelegram = "TELEGRAM"
	ViaWeb      = "WEB"
	ViaAdmin    = "ADMIN"
)

var (
	// ErrReportNotFound indicates the target report does not exist.
	ErrReportNotFound = errors.New("report not found")

	// ErrForbiddenReportAccess indicates the caller is not allowed to view or mutate the report.
	ErrForbiddenReportAccess = errors.New("user is not authorized to access this report")

	// ErrInvalidTransition indicates a status transition is not permitted by the state machine.
	ErrInvalidTransition = errors.New("invalid report status transition")

	// ErrAlreadyClaimed indicates the report is no longer in DISPATCHED status for claiming.
	ErrAlreadyClaimed = errors.New("report has already been claimed or is unavailable")

	// ErrSpecializationMismatch indicates the technician's specialization does not match the report's category.
	ErrSpecializationMismatch = errors.New("technician specialization does not match report category")

	// ErrTechnicianNotActive indicates the technician account does not exist or is inactive/disabled.
	ErrTechnicianNotActive = errors.New("technician is not active")

	// ErrAfterPhotoRequired indicates a technician attempted to complete a report without an AFTER photo.
	ErrAfterPhotoRequired = errors.New("at least one AFTER photo is required before completing the report")
)

// ValidationError carries field-level validation errors for 400 VALIDATION_ERROR responses.
type ValidationError struct {
	Fields []httpx.FieldError
}

func (e *ValidationError) Error() string {
	return "report validation failed"
}

// AllowedTransitions defines the strict state machine for reports.status (system-workflow.md §1).
var allowedTransitions = map[string]map[string]bool{
	StatusSubmitted: {
		StatusDispatched:  true,
		StatusNeedsReview: true,
		StatusRejected:    true,
	},
	StatusNeedsReview: {
		StatusDispatched: true,
		StatusRejected:   true,
	},
	StatusDispatched: {
		StatusAssigned: true,
		StatusRejected: true,
	},
	StatusAssigned: {
		StatusInProgress: true,
		StatusDispatched: true,
	},
	StatusInProgress: {
		StatusCompleted:  true,
		StatusDispatched: true,
	},
	StatusCompleted: {
		StatusDispatched: true,
	},
	StatusRejected: {},
}

// CanTransition reports whether transitioning from fromStatus to toStatus is permitted by the state machine.
func CanTransition(fromStatus, toStatus string) bool {
	next, ok := allowedTransitions[strings.TrimSpace(fromStatus)]
	if !ok {
		return false
	}
	return next[strings.TrimSpace(toStatus)]
}

// IsValidCategory reports whether cat is CLASSROOM or PUBLIC_INFRASTRUCTURE.
func IsValidCategory(cat string) bool {
	switch strings.TrimSpace(cat) {
	case CategoryClassroom, CategoryPublicInfrastructure:
		return true
	default:
		return false
	}
}

// IsValidPriority reports whether p is within the 1..5 priority scale.
func IsValidPriority(p int) bool {
	return p >= 1 && p <= 5
}

// IsValidStatus reports whether st is a recognized report workflow status.
func IsValidStatus(st string) bool {
	switch strings.TrimSpace(st) {
	case StatusSubmitted, StatusNeedsReview, StatusDispatched, StatusAssigned, StatusInProgress, StatusCompleted, StatusRejected:
		return true
	default:
		return false
	}
}

// IsValidAIStatus reports whether st is a recognized AI analysis status.
func IsValidAIStatus(st string) bool {
	switch strings.TrimSpace(st) {
	case AIStatusPending, AIStatusProcessing, AIStatusCompleted, AIStatusFailed, AIStatusSkipped:
		return true
	default:
		return false
	}
}

// IsValidUUID reports whether raw is a syntactically valid 36-character UUID (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).
func IsValidUUID(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// FormatTicketCode formats a sequential ticket_number as ILP-000123.
func FormatTicketCode(ticketNumber int64) string {
	return fmt.Sprintf("ILP-%06d", ticketNumber)
}

// FormatMapsURL produces a Google Maps query URL when both latitude and longitude are present.
func FormatMapsURL(lat, lng *float64) string {
	if lat == nil || lng == nil {
		return ""
	}
	return fmt.Sprintf("https://www.google.com/maps?q=%.6f,%.6f", *lat, *lng)
}

// SLAPolicy holds the 24/7 calendar SLA durations per priority level and for manual review ([D-17], [D-22]).
type SLAPolicy struct {
	ManualReview time.Duration
	P5Response   time.Duration
	P5Resolution time.Duration
	P4Response   time.Duration
	P4Resolution time.Duration
	P3Response   time.Duration
	P3Resolution time.Duration
	P2Response   time.Duration
	P2Resolution time.Duration
	P1Response   time.Duration
	P1Resolution time.Duration
}

// DefaultSLAPolicy returns the default 24/7 calendar SLA durations defined in system-workflow.md §2.7.
func DefaultSLAPolicy() SLAPolicy {
	return SLAPolicy{
		ManualReview: 15 * time.Minute,
		P5Response:   15 * time.Minute,
		P5Resolution: 24 * time.Hour,
		P4Response:   1 * time.Hour,
		P4Resolution: 48 * time.Hour,
		P3Response:   4 * time.Hour,
		P3Resolution: 72 * time.Hour,
		P2Response:   12 * time.Hour,
		P2Resolution: 120 * time.Hour,
		P1Response:   12 * time.Hour,
		P1Resolution: 120 * time.Hour,
	}
}

// DueDates computes the 24/7 calendar response_due_at and resolution_due_at from baseTime for priorityScore (1..5).
func (p SLAPolicy) DueDates(priorityScore int, baseTime time.Time) (responseDueAt time.Time, resolutionDueAt time.Time) {
	pol := p.withDefaults()
	switch priorityScore {
	case 5:
		return baseTime.Add(pol.P5Response), baseTime.Add(pol.P5Resolution)
	case 4:
		return baseTime.Add(pol.P4Response), baseTime.Add(pol.P4Resolution)
	case 3:
		return baseTime.Add(pol.P3Response), baseTime.Add(pol.P3Resolution)
	case 2:
		return baseTime.Add(pol.P2Response), baseTime.Add(pol.P2Resolution)
	default:
		return baseTime.Add(pol.P1Response), baseTime.Add(pol.P1Resolution)
	}
}

// ReviewDueAt computes the manual review SLA deadline from needsReviewAt ([D-22]).
func (p SLAPolicy) ReviewDueAt(needsReviewAt time.Time) time.Time {
	pol := p.withDefaults()
	return needsReviewAt.Add(pol.ManualReview)
}

func (p SLAPolicy) withDefaults() SLAPolicy {
	def := DefaultSLAPolicy()
	if p.ManualReview <= 0 {
		p.ManualReview = def.ManualReview
	}
	if p.P5Response <= 0 {
		p.P5Response = def.P5Response
	}
	if p.P5Resolution <= 0 {
		p.P5Resolution = def.P5Resolution
	}
	if p.P4Response <= 0 {
		p.P4Response = def.P4Response
	}
	if p.P4Resolution <= 0 {
		p.P4Resolution = def.P4Resolution
	}
	if p.P3Response <= 0 {
		p.P3Response = def.P3Response
	}
	if p.P3Resolution <= 0 {
		p.P3Resolution = def.P3Resolution
	}
	if p.P2Response <= 0 {
		p.P2Response = def.P2Response
	}
	if p.P2Resolution <= 0 {
		p.P2Resolution = def.P2Resolution
	}
	if p.P1Response <= 0 {
		p.P1Response = def.P1Response
	}
	if p.P1Resolution <= 0 {
		p.P1Resolution = def.P1Resolution
	}
	return p
}

// LocationView represents the structured location block in API responses.
type LocationView struct {
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
	AccuracyM *float32 `json:"accuracy_m,omitempty"`
	Note      *string  `json:"note,omitempty"`
	MapsURL   string   `json:"maps_url,omitempty"`
}

// ClassificationView represents the structured classification block in API responses.
type ClassificationView struct {
	LocationCategory *string `json:"location_category"`
	CategorySource   *string `json:"category_source,omitempty"`
	PriorityScore    *int    `json:"priority_score"`
	PrioritySource   *string `json:"priority_source,omitempty"`
	DamageSummary    *string `json:"damage_summary,omitempty"`
	PriorityReason   *string `json:"priority_reason,omitempty"`
}

// SLAView represents the structured SLA deadlines and breach flags in API responses.
type SLAView struct {
	ReviewDueAt        *time.Time `json:"review_due_at,omitempty"`
	ReviewBreached     bool       `json:"review_breached"`
	ResponseDueAt      *time.Time `json:"response_due_at,omitempty"`
	ResponseBreached   bool       `json:"response_breached"`
	ResolutionDueAt    *time.Time `json:"resolution_due_at,omitempty"`
	ResolutionBreached bool       `json:"resolution_breached"`
}

// TimestampsView represents lifecycle timestamps in API responses.
type TimestampsView struct {
	CreatedAt     time.Time  `json:"created_at"`
	NeedsReviewAt *time.Time `json:"needs_review_at,omitempty"`
	DispatchedAt  *time.Time `json:"dispatched_at,omitempty"`
	AssignedAt    *time.Time `json:"assigned_at,omitempty"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// AssigneeView represents the assigned technician summary in report details.
type AssigneeView struct {
	ID             string `json:"id"`
	FullName       string `json:"full_name"`
	Specialization string `json:"specialization,omitempty"`
}

// Report represents a campus facility damage report row and its associated response projections.
type Report struct {
	ID                     string                  `json:"id"`
	TicketNumber           int64                   `json:"ticket_number"`
	TicketCode             string                  `json:"ticket_code"`
	ReporterID             string                  `json:"reporter_id"`
	Description            string                  `json:"description"`
	LocationNote           *string                 `json:"location_note"`
	Latitude               *float64                `json:"latitude,omitempty"`
	Longitude              *float64                `json:"longitude,omitempty"`
	GPSAccuracyM           *float32                `json:"gps_accuracy_m,omitempty"`
	Status                 string                  `json:"status"`
	AIStatus               string                  `json:"ai_status"`
	LocationCategory       *string                 `json:"location_category"`
	CategorySource         *string                 `json:"category_source,omitempty"`
	PriorityScore          *int                    `json:"priority_score"`
	PrioritySource         *string                 `json:"priority_source,omitempty"`
	DamageSummary          *string                 `json:"damage_summary,omitempty"`
	PriorityReason         *string                 `json:"priority_reason,omitempty"`
	AssignedTechnicianID   *string                 `json:"assigned_technician_id,omitempty"`
	AssignedTechnicianName string                  `json:"-"`
	AssignedTechnicianSpec string                  `json:"-"`
	CreatedAt              time.Time               `json:"created_at"`
	NeedsReviewAt          *time.Time              `json:"needs_review_at,omitempty"`
	ReviewDueAt            *time.Time              `json:"review_due_at,omitempty"`
	ReviewEscalatedAt      *time.Time              `json:"-"`
	DispatchedAt           *time.Time              `json:"dispatched_at,omitempty"`
	AssignedAt             *time.Time              `json:"assigned_at,omitempty"`
	StartedAt              *time.Time              `json:"started_at,omitempty"`
	CompletedAt            *time.Time              `json:"completed_at,omitempty"`
	ResponseDueAt          *time.Time              `json:"response_due_at,omitempty"`
	ResolutionDueAt        *time.Time              `json:"resolution_due_at,omitempty"`
	ResponseEscalatedAt    *time.Time              `json:"-"`
	ResolutionEscalatedAt  *time.Time              `json:"-"`
	UpdatedAt              time.Time               `json:"updated_at"`
	Location               LocationView            `json:"location"`
	Classification         ClassificationView      `json:"classification"`
	SLA                    SLAView                 `json:"sla"`
	Assignee               *AssigneeView           `json:"assignee"`
	Timestamps             TimestampsView          `json:"timestamps"`
	Attachments            []attachment.Attachment `json:"attachments,omitempty"`
	ReviewBreached         bool                    `json:"review_breached"`
	ResponseBreached       bool                    `json:"response_breached"`
	ResolutionBreached     bool                    `json:"resolution_breached"`
}

// PopulateComputed fills TicketCode, Location, Classification, SLA, Assignee, and Timestamps views
// evaluated at now.
func (r *Report) PopulateComputed(now time.Time) {
	if r.TicketNumber > 0 {
		r.TicketCode = FormatTicketCode(r.TicketNumber)
	}
	r.Location = LocationView{
		Latitude:  r.Latitude,
		Longitude: r.Longitude,
		AccuracyM: r.GPSAccuracyM,
		Note:      r.LocationNote,
		MapsURL:   FormatMapsURL(r.Latitude, r.Longitude),
	}
	r.Classification = ClassificationView{
		LocationCategory: r.LocationCategory,
		CategorySource:   r.CategorySource,
		PriorityScore:    r.PriorityScore,
		PrioritySource:   r.PrioritySource,
		DamageSummary:    r.DamageSummary,
		PriorityReason:   r.PriorityReason,
	}

	reviewBreached := r.Status == StatusNeedsReview && r.ReviewDueAt != nil && now.After(*r.ReviewDueAt)
	responseBreached := false
	if r.ResponseDueAt != nil {
		if r.AssignedAt != nil {
			responseBreached = r.AssignedAt.After(*r.ResponseDueAt)
		} else if r.Status == StatusDispatched {
			responseBreached = now.After(*r.ResponseDueAt)
		}
	}
	resolutionBreached := false
	if r.ResolutionDueAt != nil {
		if r.CompletedAt != nil {
			resolutionBreached = r.CompletedAt.After(*r.ResolutionDueAt)
		} else if r.Status == StatusDispatched || r.Status == StatusAssigned || r.Status == StatusInProgress {
			resolutionBreached = now.After(*r.ResolutionDueAt)
		}
	}

	r.ReviewBreached = reviewBreached
	r.ResponseBreached = responseBreached
	r.ResolutionBreached = resolutionBreached
	r.SLA = SLAView{
		ReviewDueAt:        r.ReviewDueAt,
		ReviewBreached:     reviewBreached,
		ResponseDueAt:      r.ResponseDueAt,
		ResponseBreached:   responseBreached,
		ResolutionDueAt:    r.ResolutionDueAt,
		ResolutionBreached: resolutionBreached,
	}

	if r.AssignedTechnicianID != nil && *r.AssignedTechnicianID != "" {
		r.Assignee = &AssigneeView{
			ID:             *r.AssignedTechnicianID,
			FullName:       r.AssignedTechnicianName,
			Specialization: r.AssignedTechnicianSpec,
		}
	} else {
		r.Assignee = nil
	}

	r.Timestamps = TimestampsView{
		CreatedAt:     r.CreatedAt,
		NeedsReviewAt: r.NeedsReviewAt,
		DispatchedAt:  r.DispatchedAt,
		AssignedAt:    r.AssignedAt,
		StartedAt:     r.StartedAt,
		CompletedAt:   r.CompletedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

// StatusHistoryEntry represents a row in report_status_history.
type StatusHistoryEntry struct {
	ID                int64     `json:"id"`
	ReportID          string    `json:"report_id"`
	FromStatus        *string   `json:"from_status"`
	ToStatus          string    `json:"to_status"`
	ActorType         string    `json:"actor_type"`
	ActorUserID       *string   `json:"actor_user_id,omitempty"`
	ActorTechnicianID *string   `json:"actor_technician_id,omitempty"`
	Note              *string   `json:"note,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// ClassificationChangeEntry represents an audit row in report_classification_changes ([D-25]).
type ClassificationChangeEntry struct {
	ID                  int64     `json:"id"`
	ReportID            string    `json:"report_id"`
	OldLocationCategory *string   `json:"old_location_category"`
	NewLocationCategory string    `json:"new_location_category"`
	OldPriorityScore    *int      `json:"old_priority_score"`
	NewPriorityScore    int       `json:"new_priority_score"`
	OldCategorySource   *string   `json:"old_category_source"`
	OldPrioritySource   *string   `json:"old_priority_source"`
	NewSource           string    `json:"new_source"`
	ChangedByUserID     string    `json:"changed_by_user_id"`
	Reason              string    `json:"reason"`
	CreatedAt           time.Time `json:"created_at"`
}

// ListFilter defines filtering and pagination parameters for listing reports.
type ListFilter struct {
	ReporterID           *string
	AssignedTechnicianID *string
	Status               string
	AIStatus             string
	Category             string
	Priority             *int
	Query                string
	From                 *time.Time
	To                   *time.Time
	SLABreached          *bool
	Page                 int
	PageSize             int
	Now                  time.Time
}
