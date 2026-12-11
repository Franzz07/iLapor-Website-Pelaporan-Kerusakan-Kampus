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

// Allowed image and video MIME types verified by magic bytes.
const (
	MimeJPEG = "image/jpeg"
	MimePNG  = "image/png"
	MimeWebP = "image/webp"
	MimeMP4  = "video/mp4"
	MimeWebM = "video/webm"
)

// Default per-file size limits for evidence media.
const (
	DefaultImageMaxBytes int64 = 5 * 1024 * 1024
	DefaultVideoMaxBytes int64 = 25 * 1024 * 1024
)

// IsImageMime reports whether mimeType is one of the allowed photo types.
func IsImageMime(mimeType string) bool {
	return mimeType == MimeJPEG || mimeType == MimePNG || mimeType == MimeWebP
}

// IsVideoMime reports whether mimeType is one of the allowed video types.
func IsVideoMime(mimeType string) bool {
	return mimeType == MimeMP4 || mimeType == MimeWebM
}

// MediaPolicy decides which media types are accepted and the per-type size limit.
// The limit is chosen only after the magic bytes identify the real type.
type MediaPolicy struct {
	ImageMaxBytes int64
	VideoMaxBytes int64
	AllowVideo    bool
}

func (p MediaPolicy) normalized() MediaPolicy {
	if p.ImageMaxBytes <= 0 {
		p.ImageMaxBytes = DefaultImageMaxBytes
	}
	if p.VideoMaxBytes <= 0 {
		p.VideoMaxBytes = DefaultVideoMaxBytes
	}
	return p
}

// LargestMaxBytes returns the biggest single-file size this policy can accept.
func (p MediaPolicy) LargestMaxBytes() int64 {
	p = p.normalized()
	if p.AllowVideo && p.VideoMaxBytes > p.ImageMaxBytes {
		return p.VideoMaxBytes
	}
	return p.ImageMaxBytes
}

var (
	// ErrEmptyFile indicates a 0-byte upload stream.
	ErrEmptyFile = errors.New("uploaded file is empty")

	// ErrUnsupportedFileType indicates magic bytes are not JPEG, PNG, WebP, MP4, or WebM.
	ErrUnsupportedFileType = errors.New("unsupported file format; only JPEG, PNG, WebP, MP4, and WebM are allowed")

	// ErrFileTooLarge indicates the stream exceeded its per-file size limit.
	ErrFileTooLarge = errors.New("uploaded file exceeds maximum size limit")

	// ErrImageTooLarge indicates a photo exceeded the image size limit (wraps ErrFileTooLarge).
	ErrImageTooLarge = fmt.Errorf("%w: photo", ErrFileTooLarge)

	// ErrVideoTooLarge indicates a video exceeded the video size limit (wraps ErrFileTooLarge).
	ErrVideoTooLarge = fmt.Errorf("%w: video", ErrFileTooLarge)

	// ErrVideoNotAllowed indicates a valid video was sent where only photos are accepted (AFTER evidence).
	ErrVideoNotAllowed = errors.New("video is not allowed for this attachment kind")

	// ErrLastEvidence indicates a reporter tried to delete the only remaining BEFORE evidence of a report.
	ErrLastEvidence = errors.New("report must keep at least one evidence attachment")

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

// Attachment represents a report photo or video attachment metadata row.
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
	TelegramFileID         *string
}
