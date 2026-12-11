package attachment

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"ilapor/backend/internal/platform/database"
)

// Store defines the persistence contract required by the Attachment service.
type Store interface {
	GetReportAccessInfo(ctx context.Context, reportID string) (ReportAccessInfo, error)
	GetTechnicianByUserID(ctx context.Context, userID string) (technicianID string, isActive bool, err error)
	CountByReportAndKind(ctx context.Context, reportID, kind string) (int, error)
	SaveWithLimitTx(ctx context.Context, maxFiles int, rec CreateRecord) (Attachment, error)
	ListByReport(ctx context.Context, reportID string) ([]Attachment, error)
	GetByID(ctx context.Context, reportID, attachmentID string) (Attachment, error)
	DeleteByID(ctx context.Context, reportID, attachmentID string, keepOneBefore bool) (storageKey string, err error)
}

// Repository implements Store against PostgreSQL using pgx/v5 parameterized queries and transactions.
type Repository struct {
	db *database.DB
}

// NewRepository constructs a PostgreSQL-backed Attachment repository.
func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

// GetReportAccessInfo retrieves the report's ownership and both denormalized (reports.assigned_technician_id)
// and canonical (report_assignments WHERE released_at IS NULL) assignment fields for authorization checks.
func (r *Repository) GetReportAccessInfo(ctx context.Context, reportID string) (ReportAccessInfo, error) {
	var info ReportAccessInfo
	err := r.db.Pool().QueryRow(ctx, `
		SELECT r.id,
		       r.reporter_id,
		       r.assigned_technician_id,
		       (
		           SELECT ra.technician_id
		             FROM report_assignments ra
		            WHERE ra.report_id = r.id
		              AND ra.released_at IS NULL
		            LIMIT 1
		       ) AS active_assignment_technician_id,
		       r.status
		  FROM reports r
		 WHERE r.id = $1
	`, strings.TrimSpace(reportID)).Scan(
		&info.ID,
		&info.ReporterID,
		&info.AssignedTechnicianID,
		&info.ActiveAssignmentTechID,
		&info.Status,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return ReportAccessInfo{}, ErrReportNotFound
		}
		return ReportAccessInfo{}, fmt.Errorf("get report access info: %w", err)
	}
	return info, nil
}

// GetTechnicianByUserID looks up the caller's technician ID and active status by user_id.
func (r *Repository) GetTechnicianByUserID(ctx context.Context, userID string) (string, bool, error) {
	var techID string
	var isActive bool
	err := r.db.Pool().QueryRow(ctx, `
		SELECT id, is_active
		  FROM technicians
		 WHERE user_id = $1
	`, strings.TrimSpace(userID)).Scan(&techID, &isActive)
	if err != nil {
		if database.IsNotFound(err) {
			return "", false, ErrForbiddenReportAccess
		}
		return "", false, fmt.Errorf("get technician by user id: %w", err)
	}
	return techID, isActive, nil
}

// CountByReportAndKind returns the current count of attachments of kind on reportID.
func (r *Repository) CountByReportAndKind(ctx context.Context, reportID, kind string) (int, error) {
	var count int
	err := r.db.Pool().QueryRow(ctx, `
		SELECT count(*)
		  FROM report_attachments
		 WHERE report_id = $1 AND kind = $2
	`, strings.TrimSpace(reportID), kind).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count attachments: %w", err)
	}
	return count, nil
}

// SaveWithLimitTx locks the actor and parent report rows in canonical deadlock-free order
// (technicians FOR SHARE -> reports FOR UPDATE -> report_assignments FOR SHARE), re-verifies
// ownership/active-assignment authorization inside the transaction (preventing TOCTOU race conditions),
// verifies the attachment count for kind does not exceed maxFiles, and inserts the attachment metadata atomically.
func (r *Repository) SaveWithLimitTx(ctx context.Context, maxFiles int, rec CreateRecord) (Attachment, error) {
	var created Attachment
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// 1. For AFTER uploads, lock the technician row first (FOR SHARE) in canonical lock order
		// (technicians -> reports -> report_assignments, matching backend-design.md §6) and verify
		// the technician is still active at commit time.
		if rec.Kind == KindAfter {
			if rec.UploadedByTechnicianID == nil || strings.TrimSpace(*rec.UploadedByTechnicianID) == "" {
				return ErrForbiddenReportAccess
			}
			var techIsActive bool
			var techOnboarding string
			if err := tx.QueryRow(ctx, `
				SELECT is_active, onboarding_status
				  FROM technicians
				 WHERE id = $1
				   FOR SHARE
			`, strings.TrimSpace(*rec.UploadedByTechnicianID)).Scan(&techIsActive, &techOnboarding); err != nil {
				if database.IsNotFound(err) {
					return ErrForbiddenReportAccess
				}
				return fmt.Errorf("lock technician for after attachment: %w", err)
			}
			if !techIsActive || techOnboarding != "ACTIVE" {
				return ErrForbiddenReportAccess
			}
		}

		// 2. Lock the parent report row (FOR UPDATE) to serialize concurrent uploads and assignment changes.
		var lockedReportID, reporterID, reportStatus string
		var assignedTechID *string
		if err := tx.QueryRow(ctx, `
			SELECT id, reporter_id, assigned_technician_id, status
			  FROM reports
			 WHERE id = $1
			   FOR UPDATE
		`, rec.ReportID).Scan(&lockedReportID, &reporterID, &assignedTechID, &reportStatus); err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for attachment insert: %w", err)
		}

		// 3. Re-verify authorization inside the transaction under locks.
		switch rec.Kind {
		case KindBefore:
			if rec.UploadedByUserID == nil || reporterID != strings.TrimSpace(*rec.UploadedByUserID) {
				return ErrForbiddenReportAccess
			}
		case KindAfter:
			techID := strings.TrimSpace(*rec.UploadedByTechnicianID)
			if reportStatus != "ASSIGNED" && reportStatus != "IN_PROGRESS" {
				return ErrForbiddenReportAccess
			}
			if assignedTechID == nil || *assignedTechID != techID {
				return ErrForbiddenReportAccess
			}
			// Lock and verify the canonical active row in report_assignments (WHERE released_at IS NULL)
			var activeAssignedTechID string
			if err := tx.QueryRow(ctx, `
				SELECT technician_id
				  FROM report_assignments
				 WHERE report_id = $1
				   AND released_at IS NULL
				   FOR SHARE
			`, rec.ReportID).Scan(&activeAssignedTechID); err != nil {
				if database.IsNotFound(err) {
					return ErrForbiddenReportAccess
				}
				return fmt.Errorf("verify active report assignment in tx: %w", err)
			}
			if activeAssignedTechID != techID {
				return ErrForbiddenReportAccess
			}
		default:
			return ErrForbiddenReportAccess
		}

		var currentCount int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM report_attachments WHERE report_id = $1 AND kind = $2
		`, rec.ReportID, rec.Kind).Scan(&currentCount); err != nil {
			return fmt.Errorf("count attachments in tx: %w", err)
		}
		if currentCount >= maxFiles {
			return ErrTooManyAttachments
		}

		err := tx.QueryRow(ctx, `
			INSERT INTO report_attachments (
				report_id, kind, storage_key, original_filename, mime_type,
				size_bytes, sha256, source, uploaded_by_user_id, uploaded_by_technician_id, telegram_file_id
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			RETURNING id, report_id, kind, storage_key, COALESCE(original_filename, ''),
			          mime_type, size_bytes, sha256, source,
			          uploaded_by_user_id, uploaded_by_technician_id, created_at
		`,
			rec.ReportID, rec.Kind, rec.StorageKey, rec.OriginalFilename, rec.MimeType,
			rec.SizeBytes, rec.SHA256, rec.Source, rec.UploadedByUserID, rec.UploadedByTechnicianID, rec.TelegramFileID,
		).Scan(
			&created.ID, &created.ReportID, &created.Kind, &created.StorageKey, &created.OriginalFilename,
			&created.MimeType, &created.SizeBytes, &created.SHA256, &created.Source,
			&created.UploadedByUserID, &created.UploadedByTechnicianID, &created.CreatedAt,
		)
		if err != nil {
			return fmt.Errorf("insert report_attachment: %w", err)
		}
		created.PopulateURL()
		return nil
	})
	if err != nil {
		return Attachment{}, err
	}
	return created, nil
}

// ListByReport returns all attachments belonging to reportID ordered by creation time.
func (r *Repository) ListByReport(ctx context.Context, reportID string) ([]Attachment, error) {
	rows, err := r.db.Pool().Query(ctx, `
		SELECT id, report_id, kind, storage_key, COALESCE(original_filename, ''),
		       mime_type, size_bytes, sha256, source,
		       uploaded_by_user_id, uploaded_by_technician_id, created_at
		  FROM report_attachments
		 WHERE report_id = $1
		 ORDER BY created_at ASC, id ASC
	`, strings.TrimSpace(reportID))
	if err != nil {
		return nil, fmt.Errorf("query report_attachments: %w", err)
	}
	defer rows.Close()

	list := make([]Attachment, 0)
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(
			&a.ID, &a.ReportID, &a.Kind, &a.StorageKey, &a.OriginalFilename,
			&a.MimeType, &a.SizeBytes, &a.SHA256, &a.Source,
			&a.UploadedByUserID, &a.UploadedByTechnicianID, &a.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan report_attachment: %w", err)
		}
		a.PopulateURL()
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate report_attachments: %w", err)
	}
	return list, nil
}

// GetByID retrieves a single attachment ensuring it belongs to reportID.
func (r *Repository) GetByID(ctx context.Context, reportID, attachmentID string) (Attachment, error) {
	var a Attachment
	err := r.db.Pool().QueryRow(ctx, `
		SELECT id, report_id, kind, storage_key, COALESCE(original_filename, ''),
		       mime_type, size_bytes, sha256, source,
		       uploaded_by_user_id, uploaded_by_technician_id, created_at
		  FROM report_attachments
		 WHERE id = $1 AND report_id = $2
	`, strings.TrimSpace(attachmentID), strings.TrimSpace(reportID)).Scan(
		&a.ID, &a.ReportID, &a.Kind, &a.StorageKey, &a.OriginalFilename,
		&a.MimeType, &a.SizeBytes, &a.SHA256, &a.Source,
		&a.UploadedByUserID, &a.UploadedByTechnicianID, &a.CreatedAt,
	)
	if err != nil {
		if database.IsNotFound(err) {
			return Attachment{}, ErrAttachmentNotFound
		}
		return Attachment{}, fmt.Errorf("get attachment by id: %w", err)
	}
	a.PopulateURL()
	return a, nil
}

// DeleteByID deletes an attachment row belonging to reportID and returns its storage_key for file removal.
// With keepOneBefore, the parent report row is locked and deleting the last BEFORE attachment is refused
// with ErrLastEvidence, so concurrent deletes cannot leave a report without evidence.
func (r *Repository) DeleteByID(ctx context.Context, reportID, attachmentID string, keepOneBefore bool) (string, error) {
	var storageKey string
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		if keepOneBefore {
			var lockedID string
			if err := tx.QueryRow(ctx, `SELECT id FROM reports WHERE id = $1 FOR UPDATE`,
				strings.TrimSpace(reportID)).Scan(&lockedID); err != nil {
				if database.IsNotFound(err) {
					return ErrReportNotFound
				}
				return fmt.Errorf("lock report for attachment delete: %w", err)
			}
		}

		var kind string
		err := tx.QueryRow(ctx, `
			DELETE FROM report_attachments
			 WHERE id = $1 AND report_id = $2
			RETURNING storage_key, kind
		`, strings.TrimSpace(attachmentID), strings.TrimSpace(reportID)).Scan(&storageKey, &kind)
		if err != nil {
			if database.IsNotFound(err) {
				return ErrAttachmentNotFound
			}
			return fmt.Errorf("delete attachment by id: %w", err)
		}

		if keepOneBefore && kind == KindBefore {
			var remaining int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM report_attachments WHERE report_id = $1 AND kind = $2
			`, strings.TrimSpace(reportID), KindBefore).Scan(&remaining); err != nil {
				return fmt.Errorf("count remaining before attachments: %w", err)
			}
			if remaining == 0 {
				return ErrLastEvidence
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return storageKey, nil
}
