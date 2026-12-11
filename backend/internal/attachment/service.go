package attachment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/storage"
)

// Service coordinates attachment authorization, streaming file validation, filesystem storage,
// and database metadata persistence with compensation cleanup on failure.
type Service struct {
	store         Store
	fileStor      storage.Storage
	maxBytes      int64
	videoMaxBytes int64
	maxFiles      int
}

// NewService constructs an Attachment service. maxBytes is the per-photo limit and maxFiles the
// per-report, per-kind attachment count (photos and videos combined). The video limit defaults to
// DefaultVideoMaxBytes and can be changed with WithVideoMaxBytes.
func NewService(store Store, fileStor storage.Storage, maxBytes int64, maxFiles int) *Service {
	if maxBytes <= 0 {
		maxBytes = DefaultImageMaxBytes
	}
	if maxFiles <= 0 {
		maxFiles = 5
	}
	return &Service{
		store:         store,
		fileStor:      fileStor,
		maxBytes:      maxBytes,
		videoMaxBytes: DefaultVideoMaxBytes,
		maxFiles:      maxFiles,
	}
}

// WithVideoMaxBytes sets the per-video size limit (ignored when <= 0) and returns s.
func (s *Service) WithVideoMaxBytes(n int64) *Service {
	if n > 0 {
		s.videoMaxBytes = n
	}
	return s
}

// MaxBytes returns the configured per-photo upload size limit in bytes.
func (s *Service) MaxBytes() int64 {
	return s.maxBytes
}

// VideoMaxBytes returns the configured per-video upload size limit in bytes.
func (s *Service) VideoMaxBytes() int64 {
	return s.videoMaxBytes
}

// PolicyFor returns the media policy for kind: BEFORE accepts photos and videos, AFTER photos only.
func (s *Service) PolicyFor(kind string) MediaPolicy {
	return MediaPolicy{
		ImageMaxBytes: s.maxBytes,
		VideoMaxBytes: s.videoMaxBytes,
		AllowVideo:    kind == KindBefore,
	}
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
// the photo or video to shared storage, and records BEFORE attachment metadata in PostgreSQL.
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

	verified, err := StreamValidateAndStoreMedia(ctx, s.fileStor, KindBefore, in.Reader, s.PolicyFor(KindBefore), in.DeclaredSize)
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

	verified, err := StreamValidateAndStoreMedia(ctx, s.fileStor, KindAfter, in.Reader, s.PolicyFor(KindAfter), in.DeclaredSize)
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

// UploadAfterByTechnician stores an AFTER photo received from the Telegram bot for a technician without a web
// account. Authorization (active, onboarded, current assignee, ASSIGNED/IN_PROGRESS) is re-verified under row
// locks inside SaveWithLimitTx. The returned attachment exists in PostgreSQL only after a successful commit;
// on any failure the written file is removed.
func (s *Service) UploadAfterByTechnician(ctx context.Context, technicianID string, telegramFileID string, in UploadInput) (Attachment, error) {
	techID := strings.TrimSpace(technicianID)
	if techID == "" {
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

	verified, err := StreamValidateAndStoreMedia(ctx, s.fileStor, KindAfter, in.Reader, s.PolicyFor(KindAfter), in.DeclaredSize)
	if err != nil {
		return Attachment{}, err
	}

	var fileID *string
	if trimmed := strings.TrimSpace(telegramFileID); trimmed != "" {
		fileID = &trimmed
	}
	att, err := s.store.SaveWithLimitTx(ctx, s.maxFiles, CreateRecord{
		ReportID:               rep.ID,
		Kind:                   KindAfter,
		StorageKey:             verified.StorageKey,
		OriginalFilename:       SanitizeOriginalFilename(in.OriginalFilename),
		MimeType:               verified.MimeType,
		SizeBytes:              verified.SizeBytes,
		SHA256:                 verified.SHA256,
		Source:                 SourceTelegram,
		UploadedByTechnicianID: &techID,
		TelegramFileID:         fileID,
	})
	if err != nil {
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

// Download retrieves and verifies the attachment binary for an authorized caller, fully buffered.
// Prefer Open for streaming (videos); Download is kept for small-file callers.
func (s *Service) Download(ctx context.Context, caller auth.User, reportID, attachmentID string) (Attachment, []byte, error) {
	att, content, err := s.Open(ctx, caller, reportID, attachmentID)
	if err != nil {
		return Attachment{}, nil, err
	}
	defer content.Close()
	data, err := io.ReadAll(content)
	if err != nil {
		return Attachment{}, nil, fmt.Errorf("%w: %v", ErrStorageFailure, err)
	}
	return att, data, nil
}

// ReadSeekCloser is the verified attachment content returned by Open.
type ReadSeekCloser interface {
	io.ReadSeeker
	io.Closer
}

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

// Open authorizes caller, then verifies that the stored file's size, magic-byte MIME type, and SHA-256
// match the recorded metadata before returning a seekable stream positioned at offset 0.
// Seekable storage is hashed in a streaming pass so large videos are never fully buffered in RAM.
func (s *Service) Open(ctx context.Context, caller auth.User, reportID, attachmentID string) (Attachment, ReadSeekCloser, error) {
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

	var content ReadSeekCloser
	if rsc, ok := rc.(ReadSeekCloser); ok {
		content = rsc
	} else {
		data, readErr := io.ReadAll(io.LimitReader(rc, int64(att.SizeBytes)+1))
		_ = rc.Close()
		if readErr != nil {
			return Attachment{}, nil, fmt.Errorf("%w: %v", ErrStorageFailure, readErr)
		}
		content = nopSeekCloser{bytes.NewReader(data)}
	}

	if err := verifyStoredContent(content, att); err != nil {
		_ = content.Close()
		return Attachment{}, nil, err
	}
	return att, content, nil
}

func verifyStoredContent(content io.ReadSeeker, att Attachment) error {
	header := make([]byte, magicSniffBytes)
	n, err := io.ReadFull(content, header)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: %v", ErrStorageFailure, err)
	}
	detectedMime, _, detErr := DetectMediaMimeType(header[:n])
	if detErr != nil || detectedMime != att.MimeType {
		return ErrMetadataMismatch
	}

	hasher := sha256.New()
	_, _ = hasher.Write(header[:n])
	rest, err := io.Copy(hasher, io.LimitReader(content, int64(att.SizeBytes)))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStorageFailure, err)
	}
	if int64(n)+rest != int64(att.SizeBytes) {
		return ErrMetadataMismatch
	}
	if len(att.SHA256) > 0 && !bytes.Equal(hasher.Sum(nil), att.SHA256) {
		return ErrMetadataMismatch
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageFailure, err)
	}
	return nil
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

	// A reporter may not remove the last BEFORE evidence (a report needs at least one photo or video).
	keepOneBefore := caller.Role == auth.RoleReporter
	storageKey, err := s.store.DeleteByID(ctx, rep.ID, att.ID, keepOneBefore)
	if err != nil {
		return err
	}
	// The DB row is gone; a failed file removal only leaves an unreferenced file, never a dangling row.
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
