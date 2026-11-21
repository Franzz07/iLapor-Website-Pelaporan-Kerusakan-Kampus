package attachment

import (
	"errors"
	"fmt"
	"time"
)

// Attachment kinds supported by the report workflow.
const (
	KindBefore = "BEFORE"
	KindAfter  = "AFTER"
)

// Upload sources recorded in report_attachments.
const (
	SourceWeb      = "WEB"
	SourceTelegram = "TELEGRAM"
)

// Allowed image MIME types verified by magic bytes.
const (
	MimeJPEG = "image/jpeg"
	MimePNG  = "image/png"
	MimeWebP = "image/webp"
)

var (
	// ErrEmptyFile indicates a 0-byte upload stream.
	ErrEmptyFile = errors.New("uploaded file is empty")

	// ErrUnsupportedFileType indicates magic bytes are not JPEG, PNG, or WebP.
	ErrUnsupportedFileType = errors.New("unsupported file format; only JPEG, PNG, and WebP are allowed")

	// ErrFileTooLarge indicates the stream exceeded UPLOAD_MAX_BYTES.
	ErrFileTooLarge = errors.New("uploaded file exceeds maximum size limit")

	// ErrTooManyAttachments indicates the report already reached UPLOAD_MAX_FILES for that kind.
	ErrTooManyAttachments = errors.New("report reached maximum attachment count limit")

	// ErrMetadataMismatch indicates a mismatch between file metadata and actual binary content.
	ErrMetadataMismatch = errors.New("file metadata does not match actual file content")

	// ErrReportNotFound indicates the target report_id does not exist.
	ErrReportNotFound = errors.New("report not found")

	// ErrAttachmentNotFound indicates the target attachment_id does not exist on the report.
	ErrAttachmentNotFound = errors.New("attachment not found")

	// ErrForbiddenReportAccess indicates the caller is not authorized to access or upload to the report.
	ErrForbiddenReportAccess = errors.New("user is not authorized to access this report")

	// ErrStorageFailure indicates the underlying storage layer failed to read or write the file.
	ErrStorageFailure = errors.New("file storage operation failed")
)

// Attachment represents a report photo attachment metadata row.
// StorageKey and SHA256 carry json:"-" so internal filesystem paths/keys are never exposed to clients.
type Attachment struct {
	ID                     string    `json:"id"`
	ReportID               string    `json:"report_id"`
	Kind                   string    `json:"kind"`
	StorageKey             string    `json:"-"`
	OriginalFilename       string    `json:"original_filename,omitempty"`
	MimeType               string    `json:"mime_type"`
	SizeBytes              int       `json:"size_bytes"`
	SHA256                 []byte    `json:"-"`
	Source                 string    `json:"source"`
	UploadedByUserID       *string   `json:"uploaded_by_user_id,omitempty"`
	UploadedByTechnicianID *string   `json:"uploaded_by_technician_id,omitempty"`
	URL                    string    `json:"url"`
	CreatedAt              time.Time `json:"created_at"`
}

// PopulateURL sets the relative API download URL for this attachment.
func (a *Attachment) PopulateURL() {
	if a.ReportID != "" && a.ID != "" {
		a.URL = fmt.Sprintf("/api/v1/reports/%s/attachments/%s", a.ReportID, a.ID)
	}
}

// ReportAccessInfo holds the ownership and assignment fields of a report needed for attachment authorization.
// ActiveAssignmentTechID is read from report_assignments (WHERE released_at IS NULL) so authorization
// checks both reports.assigned_technician_id and the active report_assignments row consistently.
type ReportAccessInfo struct {
	ID                     string
	ReporterID             string
	AssignedTechnicianID   *string
	ActiveAssignmentTechID *string
	Status                 string
}

// IsConsistentlyAssignedTo reports whether the report is in an active assigned state (ASSIGNED or IN_PROGRESS)
// and both reports.assigned_technician_id and the active report_assignments row match techID.
func (r ReportAccessInfo) IsConsistentlyAssignedTo(techID string) bool {
	if techID == "" {
		return false
	}
	if r.Status != "ASSIGNED" && r.Status != "IN_PROGRESS" {
		return false
	}
	if r.AssignedTechnicianID == nil || *r.AssignedTechnicianID != techID {
		return false
	}
	if r.ActiveAssignmentTechID == nil || *r.ActiveAssignmentTechID != techID {
		return false
	}
	return true
}

// CreateRecord holds the validated metadata to insert into report_attachments.
type CreateRecord struct {
	ReportID               string
	Kind                   string
	StorageKey             string
	OriginalFilename       string
	MimeType               string
	SizeBytes              int
	SHA256                 []byte
	Source                 string
	UploadedByUserID       *string
	UploadedByTechnicianID *string
}
