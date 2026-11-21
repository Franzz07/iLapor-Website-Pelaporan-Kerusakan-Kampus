package attachment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/storage"
)

// Service coordinates attachment authorization, streaming file validation, filesystem storage,
// and database metadata persistence with compensation cleanup on failure.
type Service struct {
	store    Store
	fileStor storage.Storage
	maxBytes int64
	maxFiles int
}

// NewService constructs an Attachment service.
func NewService(store Store, fileStor storage.Storage, maxBytes int64, maxFiles int) *Service {
	if maxBytes <= 0 {
		maxBytes = 5 * 1024 * 1024
	}
	if maxFiles <= 0 {
		maxFiles = 3
	}
	return &Service{
		store:    store,
		fileStor: fileStor,
		maxBytes: maxBytes,
		maxFiles: maxFiles,
	}
}

// MaxBytes returns the configured per-file upload size limit in bytes.
func (s *Service) MaxBytes() int64 {
	return s.maxBytes
}

// MaxFiles returns the configured per-report attachment count limit per kind.
func (s *Service) MaxFiles() int {
	return s.maxFiles
}

// UploadInput describes a single incoming file upload request.
type UploadInput struct {
	ReportID         string
	OriginalFilename string
	Reader           io.Reader
	DeclaredSize     int64
}

// UploadBefore validates that caller is the REPORTER who owns ReportID, streams and validates
// the image to shared storage, and records BEFORE attachment metadata in PostgreSQL.
// If the database transaction fails after the file is written, the file is deleted immediately.
func (s *Service) UploadBefore(ctx context.Context, caller auth.User, in UploadInput) (Attachment, error) {
	if caller.Role != auth.RoleReporter {
		return Attachment{}, ErrForbiddenReportAccess
	}
	rep, err := s.store.GetReportAccessInfo(ctx, in.ReportID)
	if err != nil {
		return Attachment{}, err
	}
	if rep.ReporterID != caller.ID {
		return Attachment{}, ErrForbiddenReportAccess
	}

	// Fast pre-check before writing to disk (re-verified under FOR UPDATE row lock in SaveWithLimitTx)
	currentCount, err := s.store.CountByReportAndKind(ctx, rep.ID, KindBefore)
	if err != nil {
		return Attachment{}, err
	}
	if currentCount >= s.maxFiles {
		return Attachment{}, ErrTooManyAttachments
	}

	verified, err := StreamValidateAndStore(ctx, s.fileStor, KindBefore, in.Reader, s.maxBytes, in.DeclaredSize)
	if err != nil {
		return Attachment{}, err
	}

	callerID := caller.ID
	att, err := s.store.SaveWithLimitTx(ctx, s.maxFiles, CreateRecord{
		ReportID:         rep.ID,
		Kind:             KindBefore,
		StorageKey:       verified.StorageKey,
		OriginalFilename: SanitizeOriginalFilename(in.OriginalFilename),
		MimeType:         verified.MimeType,
		SizeBytes:        verified.SizeBytes,
		SHA256:           verified.SHA256,
		Source:           SourceWeb,
		UploadedByUserID: &callerID,
	})
	if err != nil {
		// Compensation cleanup: remove orphan file when DB transaction fails
		_ = s.fileStor.Delete(context.Background(), verified.StorageKey)
		return Attachment{}, err
	}
	return att, nil
}

// UploadAfter validates that caller is an active TECHNICIAN currently assigned to ReportID,
// streams and validates the image to shared storage, and records AFTER attachment metadata.
// If the database transaction fails after the file is written, the file is deleted immediately.
func (s *Service) UploadAfter(ctx context.Context, caller auth.User, in UploadInput) (Attachment, error) {
	if caller.Role != auth.RoleTechnician {
		return Attachment{}, ErrForbiddenReportAccess
	}
	techID, isActive, err := s.store.GetTechnicianByUserID(ctx, caller.ID)
	if err != nil {
		return Attachment{}, err
	}
	if !isActive || techID == "" {
		return Attachment{}, ErrForbiddenReportAccess
	}

	rep, err := s.store.GetReportAccessInfo(ctx, in.ReportID)
	if err != nil {
		return Attachment{}, err
	}
	if !rep.IsConsistentlyAssignedTo(techID) {
		return Attachment{}, ErrForbiddenReportAccess
	}

	currentCount, err := s.store.CountByReportAndKind(ctx, rep.ID, KindAfter)
	if err != nil {
		return Attachment{}, err
	}
	if currentCount >= s.maxFiles {
		return Attachment{}, ErrTooManyAttachments
	}

	verified, err := StreamValidateAndStore(ctx, s.fileStor, KindAfter, in.Reader, s.maxBytes, in.DeclaredSize)
	if err != nil {
		return Attachment{}, err
	}

	callerUserID := caller.ID
	att, err := s.store.SaveWithLimitTx(ctx, s.maxFiles, CreateRecord{
		ReportID:               rep.ID,
		Kind:                   KindAfter,
		StorageKey:             verified.StorageKey,
		OriginalFilename:       SanitizeOriginalFilename(in.OriginalFilename),
		MimeType:               verified.MimeType,
		SizeBytes:              verified.SizeBytes,
		SHA256:                 verified.SHA256,
		Source:                 SourceWeb,
		UploadedByUserID:       &callerUserID,
		UploadedByTechnicianID: &techID,
	})
	if err != nil {
		// Compensation cleanup: remove orphan file when DB transaction fails
		_ = s.fileStor.Delete(context.Background(), verified.StorageKey)
		return Attachment{}, err
	}
	return att, nil
}

// ListByReport returns all attachment metadata for reportID if caller is authorized to view the report.
func (s *Service) ListByReport(ctx context.Context, caller auth.User, reportID string) ([]Attachment, error) {
	rep, err := s.store.GetReportAccessInfo(ctx, reportID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeViewReport(ctx, caller, rep); err != nil {
		return nil, err
	}
	return s.store.ListByReport(ctx, rep.ID)
}

// Download retrieves and verifies the attachment binary for an authorized caller.
// It verifies that the stored file's actual magic bytes, size, and SHA-256 digest match the recorded metadata.
func (s *Service) Download(ctx context.Context, caller auth.User, reportID, attachmentID string) (Attachment, []byte, error) {
	rep, err := s.store.GetReportAccessInfo(ctx, reportID)
	if err != nil {
		return Attachment{}, nil, err
	}
	if err := s.authorizeViewReport(ctx, caller, rep); err != nil {
		return Attachment{}, nil, err
	}

	att, err := s.store.GetByID(ctx, rep.ID, attachmentID)
	if err != nil {
		return Attachment{}, nil, err
	}

	rc, err := s.fileStor.Open(ctx, att.StorageKey)
	if err != nil {
		return Attachment{}, nil, fmt.Errorf("%w: %v", ErrStorageFailure, err)
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, s.maxBytes+1))
	if err != nil {
		return Attachment{}, nil, fmt.Errorf("%w: %v", ErrStorageFailure, err)
	}

	// Verify stored file content matches recorded database metadata (size, magic bytes MIME, SHA-256)
	if len(data) != att.SizeBytes {
		return Attachment{}, nil, ErrMetadataMismatch
	}
	detectedMime, _, err := DetectImageMimeType(data)
	if err != nil || detectedMime != att.MimeType {
		return Attachment{}, nil, ErrMetadataMismatch
	}
	if len(att.SHA256) > 0 {
		sum := sha256.Sum256(data)
		if !bytes.Equal(sum[:], att.SHA256) {
			return Attachment{}, nil, ErrMetadataMismatch
		}
	}

	return att, data, nil
}

// Delete removes an attachment if caller is ADMIN or the owning REPORTER (for BEFORE attachments).
func (s *Service) Delete(ctx context.Context, caller auth.User, reportID, attachmentID string) error {
	rep, err := s.store.GetReportAccessInfo(ctx, reportID)
	if err != nil {
		return err
	}
	att, err := s.store.GetByID(ctx, rep.ID, attachmentID)
	if err != nil {
		return err
	}

	switch caller.Role {
	case auth.RoleAdmin:
		// Admin is permitted to delete attachments for administrative moderation
	case auth.RoleReporter:
		if rep.ReporterID != caller.ID || att.Kind != KindBefore {
			return ErrForbiddenReportAccess
		}
	default:
		return ErrForbiddenReportAccess
	}

	storageKey, err := s.store.DeleteByID(ctx, rep.ID, att.ID)
	if err != nil {
		return err
	}
	_ = s.fileStor.Delete(context.Background(), storageKey)
	return nil
}

func (s *Service) authorizeViewReport(ctx context.Context, caller auth.User, rep ReportAccessInfo) error {
	switch caller.Role {
	case auth.RoleAdmin:
		return nil
	case auth.RoleReporter:
		if strings.TrimSpace(rep.ReporterID) != "" && rep.ReporterID == caller.ID {
			return nil
		}
		return ErrForbiddenReportAccess
	case auth.RoleTechnician:
		techID, isActive, err := s.store.GetTechnicianByUserID(ctx, caller.ID)
		if err != nil || !isActive {
			return ErrForbiddenReportAccess
		}
		if rep.IsConsistentlyAssignedTo(techID) {
			return nil
		}
		return ErrForbiddenReportAccess
	default:
		return ErrForbiddenReportAccess
	}
}
