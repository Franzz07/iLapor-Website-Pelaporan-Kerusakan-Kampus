package report

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/platform/database"
)

// CreateReportTxInput holds the validated fields for atomically creating a report,
// its BEFORE attachments, initial status history entry, and initial AI_ANALYSIS job.
type CreateReportTxInput struct {
	ReporterID   string
	Description  string
	LocationNote *string
	Latitude     *float64
	Longitude    *float64
	GPSAccuracyM *float32
	Now          time.Time
	Attachments  []attachment.CreateRecord
}

// UpdateLocationInput holds the validated location update fields for a report in SUBMITTED or NEEDS_REVIEW.
type UpdateLocationInput struct {
	ReportID     string
	ReporterID   string
	LocationNote *string
	Latitude     *float64
	Longitude    *float64
	GPSAccuracyM *float32
	Now          time.Time
}

// AIClassificationTxInput holds the validated AI classification parameters for ApplyAIClassification.
type AIClassificationTxInput struct {
	ReportID         string
	LocationCategory string
	PriorityScore    int
	DamageSummary    string
	PriorityReason   string
	Now              time.Time
}

// AdminClassificationTxInput holds the validated admin classification parameters for AdminSetClassification ([D-25]).
type AdminClassificationTxInput struct {
	ReportID         string
	AdminUserID      string
	LocationCategory string
	PriorityScore    int
	Reason           string
	Now              time.Time
}

// Store defines the transactional persistence contract for the Report module.
type Store interface {
	CreateWithBeforeAttachmentsTx(ctx context.Context, in CreateReportTxInput) (Report, error)
	GetByID(ctx context.Context, reportID string, now time.Time) (Report, error)
	List(ctx context.Context, filter ListFilter) ([]Report, int, error)
	ListHistory(ctx context.Context, reportID string) ([]StatusHistoryEntry, error)
	ListClassificationChanges(ctx context.Context, reportID string) ([]ClassificationChangeEntry, error)
	GetTechnicianAccessByUserID(ctx context.Context, userID string) (techID string, spec string, isActive bool, err error)
	HasActiveAssignment(ctx context.Context, reportID string, techID string) (bool, error)
	UpdateLocationTx(ctx context.Context, in UpdateLocationInput) (Report, error)
	MarkNeedsReviewTx(ctx context.Context, reportID string, policy SLAPolicy, note string, now time.Time) (applied bool, rep Report, err error)
	ApplyAIClassificationTx(ctx context.Context, in AIClassificationTxInput, policy SLAPolicy) (applied bool, rep Report, err error)
	AdminSetClassificationTx(ctx context.Context, in AdminClassificationTxInput, policy SLAPolicy) (Report, error)
	ClaimTx(ctx context.Context, reportID string, technicianID string, via string, now time.Time) (Report, error)
	StartWorkTx(ctx context.Context, reportID string, technicianID string, userID *string, now time.Time) (Report, error)
	CompleteTx(ctx context.Context, reportID string, technicianID string, userID *string, note string, now time.Time) (Report, error)
	RejectTx(ctx context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error)
	ReassignTx(ctx context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error)
	ReopenTx(ctx context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error)
}

// Repository implements Store against PostgreSQL using pgx/v5 parameterized queries and transactions.
type Repository struct {
	db *database.DB
}

// NewRepository constructs a PostgreSQL-backed Report repository.
func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

const selectReportColumns = `
	r.id, r.ticket_number, r.reporter_id, r.description, r.location_note,
	r.latitude::double precision, r.longitude::double precision, r.gps_accuracy_m,
	r.status, r.ai_status, r.location_category, r.category_source,
	r.priority_score::integer, r.priority_source, r.damage_summary, r.priority_reason,
	r.assigned_technician_id,
	COALESCE(t.full_name, ''), COALESCE(t.specialization, ''),
	r.created_at, r.needs_review_at, r.review_due_at, r.review_escalated_at,
	r.dispatched_at, r.assigned_at, r.started_at, r.completed_at,
	r.response_due_at, r.resolution_due_at, r.response_escalated_at, r.resolution_escalated_at,
	r.updated_at
`

func scanReportRow(row pgx.Row, now time.Time) (Report, error) {
	var r Report
	err := row.Scan(
		&r.ID, &r.TicketNumber, &r.ReporterID, &r.Description, &r.LocationNote,
		&r.Latitude, &r.Longitude, &r.GPSAccuracyM,
		&r.Status, &r.AIStatus, &r.LocationCategory, &r.CategorySource,
		&r.PriorityScore, &r.PrioritySource, &r.DamageSummary, &r.PriorityReason,
		&r.AssignedTechnicianID,
		&r.AssignedTechnicianName, &r.AssignedTechnicianSpec,
		&r.CreatedAt, &r.NeedsReviewAt, &r.ReviewDueAt, &r.ReviewEscalatedAt,
		&r.DispatchedAt, &r.AssignedAt, &r.StartedAt, &r.CompletedAt,
		&r.ResponseDueAt, &r.ResolutionDueAt, &r.ResponseEscalatedAt, &r.ResolutionEscalatedAt,
		&r.UpdatedAt,
	)
	if err != nil {
		return Report{}, err
	}
	r.PopulateComputed(now)
	return r, nil
}

func getReportWithQuerier(ctx context.Context, q database.Querier, reportID string, now time.Time) (Report, error) {
	rep, err := scanReportRow(q.QueryRow(ctx, `
		SELECT `+selectReportColumns+`
		  FROM reports r
		  LEFT JOIN technicians t ON t.id = r.assigned_technician_id
		 WHERE r.id = $1
	`, strings.TrimSpace(reportID)), now)
	if err != nil {
		if database.IsNotFound(err) {
			return Report{}, ErrReportNotFound
		}
		return Report{}, fmt.Errorf("query report by id: %w", err)
	}

	rows, err := q.Query(ctx, `
		SELECT id, report_id, kind, storage_key, COALESCE(original_filename, ''),
		       mime_type, size_bytes, sha256, source,
		       uploaded_by_user_id, uploaded_by_technician_id, created_at
		  FROM report_attachments
		 WHERE report_id = $1
		 ORDER BY created_at ASC, id ASC
	`, rep.ID)
	if err != nil {
		return Report{}, fmt.Errorf("query report attachments: %w", err)
	}
	defer rows.Close()

	atts := make([]attachment.Attachment, 0)
	for rows.Next() {
		var a attachment.Attachment
		if err := rows.Scan(
			&a.ID, &a.ReportID, &a.Kind, &a.StorageKey, &a.OriginalFilename,
			&a.MimeType, &a.SizeBytes, &a.SHA256, &a.Source,
			&a.UploadedByUserID, &a.UploadedByTechnicianID, &a.CreatedAt,
		); err != nil {
			return Report{}, fmt.Errorf("scan report attachment: %w", err)
		}
		a.PopulateURL()
		atts = append(atts, a)
	}
	if err := rows.Err(); err != nil {
		return Report{}, fmt.Errorf("iterate report attachments: %w", err)
	}
	rep.Attachments = atts
	return rep, nil
}

// CreateWithBeforeAttachmentsTx atomically inserts the report (SUBMITTED, ai_status PENDING),
// any BEFORE attachments, the initial report_status_history entry, and the initial AI_ANALYSIS job.
func (r *Repository) CreateWithBeforeAttachmentsTx(ctx context.Context, in CreateReportTxInput) (Report, error) {
	var created Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var reportID string
		err := tx.QueryRow(ctx, `
			INSERT INTO reports (
				reporter_id, description, location_note,
				latitude, longitude, gps_accuracy_m,
				status, ai_status, created_at, updated_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)
			RETURNING id
		`,
			in.ReporterID, in.Description, in.LocationNote,
			in.Latitude, in.Longitude, in.GPSAccuracyM,
			StatusSubmitted, AIStatusPending, in.Now,
		).Scan(&reportID)
		if err != nil {
			return fmt.Errorf("insert report: %w", err)
		}

		for _, rec := range in.Attachments {
			_, err := tx.Exec(ctx, `
				INSERT INTO report_attachments (
					report_id, kind, storage_key, original_filename, mime_type,
					size_bytes, sha256, source, uploaded_by_user_id, created_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			`,
				reportID, attachment.KindBefore, rec.StorageKey, rec.OriginalFilename, rec.MimeType,
				rec.SizeBytes, rec.SHA256, attachment.SourceWeb, &in.ReporterID, in.Now,
			)
			if err != nil {
				return fmt.Errorf("insert before attachment metadata: %w", err)
			}
		}

		initNote := "Laporan dibuat oleh pelapor."
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, note, created_at
			)
			VALUES ($1, NULL, $2, $3, $4, $5, $6)
		`, reportID, StatusSubmitted, ActorReporter, in.ReporterID, initNote, in.Now)
		if err != nil {
			return fmt.Errorf("insert initial report_status_history: %w", err)
		}

		// Enqueue initial AI_ANALYSIS job in the same transaction (backend-design.md §3 & system-workflow.md §2.1)
		payloadBytes, _ := json.Marshal(map[string]string{"report_id": reportID})
		dedupeKey := "ai:" + reportID + ":1"
		_, err = tx.Exec(ctx, `
			INSERT INTO jobs (type, payload, dedupe_key, status, run_at, created_at, updated_at)
			VALUES ('AI_ANALYSIS', $1, $2, 'QUEUED', $3, $3, $3)
			ON CONFLICT (dedupe_key) DO NOTHING
		`, payloadBytes, dedupeKey, in.Now)
		if err != nil {
			return fmt.Errorf("enqueue initial AI_ANALYSIS job: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, in.Now)
		if err != nil {
			return err
		}
		created = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return created, nil
}

// GetByID retrieves a single report along with its attachment metadata.
func (r *Repository) GetByID(ctx context.Context, reportID string, now time.Time) (Report, error) {
	return getReportWithQuerier(ctx, r.db.Pool(), reportID, now)
}

// GetTechnicianAccessByUserID returns the technician ID, specialization, and active status for a user_id.
func (r *Repository) GetTechnicianAccessByUserID(ctx context.Context, userID string) (string, string, bool, error) {
	var techID, spec string
	var isActive bool
	var onboarding string
	err := r.db.Pool().QueryRow(ctx, `
		SELECT id, COALESCE(specialization, ''), is_active, onboarding_status
		  FROM technicians
		 WHERE user_id = $1
	`, strings.TrimSpace(userID)).Scan(&techID, &spec, &isActive, &onboarding)
	if err != nil {
		if database.IsNotFound(err) {
			return "", "", false, ErrForbiddenReportAccess
		}
		return "", "", false, fmt.Errorf("get technician by user id: %w", err)
	}
	return techID, spec, isActive && onboarding != "DISABLED", nil
}

// HasActiveAssignment checks whether report_assignments has an active (released_at IS NULL) row for reportID and techID.
func (r *Repository) HasActiveAssignment(ctx context.Context, reportID string, techID string) (bool, error) {
	var exists bool
	err := r.db.Pool().QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			  FROM report_assignments
			 WHERE report_id = $1
			   AND technician_id = $2
			   AND released_at IS NULL
		)
	`, strings.TrimSpace(reportID), strings.TrimSpace(techID)).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check active assignment: %w", err)
	}
	return exists, nil
}

// List returns a paginated slice of reports matching filter and the total count.
func (r *Repository) List(ctx context.Context, filter ListFilter) ([]Report, int, error) {
	var reporterParam any
	if filter.ReporterID != nil && strings.TrimSpace(*filter.ReporterID) != "" {
		reporterParam = strings.TrimSpace(*filter.ReporterID)
	}
	var statusParam any
	if strings.TrimSpace(filter.Status) != "" {
		statusParam = strings.TrimSpace(filter.Status)
	}
	var aiStatusParam any
	if strings.TrimSpace(filter.AIStatus) != "" {
		aiStatusParam = strings.TrimSpace(filter.AIStatus)
	}
	var categoryParam any
	if strings.TrimSpace(filter.Category) != "" {
		categoryParam = strings.TrimSpace(filter.Category)
	}
	var priorityParam any
	if filter.Priority != nil {
		priorityParam = *filter.Priority
	}
	var qParam any
	if strings.TrimSpace(filter.Query) != "" {
		qParam = "%" + strings.TrimSpace(filter.Query) + "%"
	}
	var fromParam any
	if filter.From != nil {
		fromParam = *filter.From
	}
	var toParam any
	if filter.To != nil {
		toParam = *filter.To
	}
	var slaBreachedParam any
	if filter.SLABreached != nil {
		slaBreachedParam = *filter.SLABreached
	}
	var assignedTechParam any
	if filter.AssignedTechnicianID != nil && strings.TrimSpace(*filter.AssignedTechnicianID) != "" {
		assignedTechParam = strings.TrimSpace(*filter.AssignedTechnicianID)
	}

	const whereClause = `
		 WHERE ($1::uuid IS NULL OR r.reporter_id = $1)
		   AND ($2::text IS NULL OR r.status = $2)
		   AND ($3::text IS NULL OR r.ai_status = $3)
		   AND ($4::text IS NULL OR r.location_category = $4)
		   AND ($5::smallint IS NULL OR r.priority_score = $5)
		   AND ($6::text IS NULL OR r.description ILIKE $6 OR COALESCE(r.location_note, '') ILIKE $6 OR COALESCE(r.damage_summary, '') ILIKE $6)
		   AND ($7::timestamptz IS NULL OR r.created_at >= $7)
		   AND ($8::timestamptz IS NULL OR r.created_at <= $8)
		   AND (
		       $9::boolean IS NULL
		       OR (
		           $9 = true AND (
		               (r.status = 'NEEDS_REVIEW' AND r.review_due_at IS NOT NULL AND $10::timestamptz > r.review_due_at)
		               OR (r.status = 'DISPATCHED' AND r.response_due_at IS NOT NULL AND $10::timestamptz > r.response_due_at)
		               OR (r.assigned_at IS NOT NULL AND r.response_due_at IS NOT NULL AND r.assigned_at > r.response_due_at)
		               OR (r.status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS') AND r.resolution_due_at IS NOT NULL AND $10::timestamptz > r.resolution_due_at)
		               OR (r.completed_at IS NOT NULL AND r.resolution_due_at IS NOT NULL AND r.completed_at > r.resolution_due_at)
		           )
		       )
		       OR (
		           $9 = false AND NOT (
		               (r.status = 'NEEDS_REVIEW' AND r.review_due_at IS NOT NULL AND $10::timestamptz > r.review_due_at)
		               OR (r.status = 'DISPATCHED' AND r.response_due_at IS NOT NULL AND $10::timestamptz > r.response_due_at)
		               OR (r.assigned_at IS NOT NULL AND r.response_due_at IS NOT NULL AND r.assigned_at > r.response_due_at)
		               OR (r.status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS') AND r.resolution_due_at IS NOT NULL AND $10::timestamptz > r.resolution_due_at)
		               OR (r.completed_at IS NOT NULL AND r.resolution_due_at IS NOT NULL AND r.completed_at > r.resolution_due_at)
		           )
		       )
		   )
		   AND ($11::uuid IS NULL OR r.assigned_technician_id = $11)
	`

	var total int
	err := r.db.Pool().QueryRow(ctx, `
		SELECT count(*)
		  FROM reports r
	`+whereClause,
		reporterParam, statusParam, aiStatusParam, categoryParam,
		priorityParam, qParam, fromParam, toParam, slaBreachedParam, filter.Now,
		assignedTechParam,
	).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count reports: %w", err)
	}

	offset := (filter.Page - 1) * filter.PageSize
	rows, err := r.db.Pool().Query(ctx, `
		SELECT `+selectReportColumns+`
		  FROM reports r
		  LEFT JOIN technicians t ON t.id = r.assigned_technician_id
	`+whereClause+`
		 ORDER BY r.created_at DESC, r.ticket_number DESC
		 LIMIT $12 OFFSET $13
	`,
		reporterParam, statusParam, aiStatusParam, categoryParam,
		priorityParam, qParam, fromParam, toParam, slaBreachedParam, filter.Now,
		assignedTechParam, filter.PageSize, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query reports list: %w", err)
	}
	defer rows.Close()

	list := make([]Report, 0)
	for rows.Next() {
		rep, err := scanReportRow(rows, filter.Now)
		if err != nil {
			return nil, 0, fmt.Errorf("scan report row: %w", err)
		}
		list = append(list, rep)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate report rows: %w", err)
	}
	return list, total, nil
}

// ListHistory returns the chronological status history for reportID.
func (r *Repository) ListHistory(ctx context.Context, reportID string) ([]StatusHistoryEntry, error) {
	rows, err := r.db.Pool().Query(ctx, `
		SELECT id, report_id, from_status, to_status, actor_type,
		       actor_user_id, actor_technician_id, note, created_at
		  FROM report_status_history
		 WHERE report_id = $1
		 ORDER BY created_at ASC, id ASC
	`, strings.TrimSpace(reportID))
	if err != nil {
		return nil, fmt.Errorf("query report_status_history: %w", err)
	}
	defer rows.Close()

	list := make([]StatusHistoryEntry, 0)
	for rows.Next() {
		var h StatusHistoryEntry
		if err := rows.Scan(
			&h.ID, &h.ReportID, &h.FromStatus, &h.ToStatus, &h.ActorType,
			&h.ActorUserID, &h.ActorTechnicianID, &h.Note, &h.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan report_status_history: %w", err)
		}
		list = append(list, h)
	}
	return list, rows.Err()
}

// ListClassificationChanges returns the chronological classification audit log for reportID ([D-25]).
func (r *Repository) ListClassificationChanges(ctx context.Context, reportID string) ([]ClassificationChangeEntry, error) {
	rows, err := r.db.Pool().Query(ctx, `
		SELECT id, report_id, old_location_category, new_location_category,
		       old_priority_score::integer, new_priority_score::integer,
		       old_category_source, old_priority_source, new_source,
		       changed_by_user_id, reason, created_at
		  FROM report_classification_changes
		 WHERE report_id = $1
		 ORDER BY created_at ASC, id ASC
	`, strings.TrimSpace(reportID))
	if err != nil {
		return nil, fmt.Errorf("query report_classification_changes: %w", err)
	}
	defer rows.Close()

	list := make([]ClassificationChangeEntry, 0)
	for rows.Next() {
		var c ClassificationChangeEntry
		if err := rows.Scan(
			&c.ID, &c.ReportID, &c.OldLocationCategory, &c.NewLocationCategory,
			&c.OldPriorityScore, &c.NewPriorityScore,
			&c.OldCategorySource, &c.OldPrioritySource, &c.NewSource,
			&c.ChangedByUserID, &c.Reason, &c.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan report_classification_changes: %w", err)
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// UpdateLocationTx updates the location fields of a report if owned by ReporterID and in SUBMITTED or NEEDS_REVIEW.
func (r *Repository) UpdateLocationTx(ctx context.Context, in UpdateLocationInput) (Report, error) {
	var updated Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var reporterID, status string
		err := tx.QueryRow(ctx, `
			SELECT reporter_id, status
			  FROM reports
			 WHERE id = $1
			   FOR UPDATE
		`, in.ReportID).Scan(&reporterID, &status)
		if err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for location update: %w", err)
		}
		if reporterID != in.ReporterID {
			return ErrForbiddenReportAccess
		}
		if status != StatusSubmitted && status != StatusNeedsReview {
			return ErrInvalidTransition
		}

		_, err = tx.Exec(ctx, `
			UPDATE reports
			   SET location_note = $2,
			       latitude = $3,
			       longitude = $4,
			       gps_accuracy_m = $5,
			       updated_at = $6
			 WHERE id = $1
		`, in.ReportID, in.LocationNote, in.Latitude, in.Longitude, in.GPSAccuracyM, in.Now)
		if err != nil {
			return fmt.Errorf("update report location: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, in.ReportID, in.Now)
		if err != nil {
			return err
		}
		updated = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return updated, nil
}

// MarkNeedsReviewTx transitions a report from SUBMITTED to NEEDS_REVIEW when AI analysis fails permanently
// or is unavailable, keeping location_category and priority_score NULL (never assigning a default priority 3)
// and setting review_due_at = now + SLA_MANUAL_REVIEW ([D-22]).
// If the report is already manually classified or no longer SUBMITTED, applied=false is returned safely.
func (r *Repository) MarkNeedsReviewTx(ctx context.Context, reportID string, policy SLAPolicy, note string, now time.Time) (bool, Report, error) {
	var applied bool
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var currentStatus string
		var catSource, prioSource *string
		err := tx.QueryRow(ctx, `
			SELECT status, category_source, priority_source
			  FROM reports
			 WHERE id = $1
			   FOR UPDATE
		`, strings.TrimSpace(reportID)).Scan(&currentStatus, &catSource, &prioSource)
		if err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for MarkNeedsReview: %w", err)
		}

		// Protect manual admin decision or non-SUBMITTED states
		if currentStatus != StatusSubmitted || catSource != nil || prioSource != nil {
			rep, err := getReportWithQuerier(ctx, tx, reportID, now)
			if err != nil {
				return err
			}
			out = rep
			applied = false
			return nil
		}

		reviewDueAt := policy.ReviewDueAt(now)
		_, err = tx.Exec(ctx, `
			UPDATE reports
			   SET status = $2,
			       ai_status = $3,
			       location_category = NULL,
			       priority_score = NULL,
			       needs_review_at = $4,
			       review_due_at = $5,
			       updated_at = $4
			 WHERE id = $1
		`, reportID, StatusNeedsReview, AIStatusFailed, now, reviewDueAt)
		if err != nil {
			return fmt.Errorf("update report to NEEDS_REVIEW: %w", err)
		}

		histNote := strings.TrimSpace(note)
		if histNote == "" {
			histNote = "Analisis AI gagal; menunggu klasifikasi manual admin."
		}
		fromSt := StatusSubmitted
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, reportID, &fromSt, StatusNeedsReview, ActorSystem, &histNote, now)
		if err != nil {
			return fmt.Errorf("insert NEEDS_REVIEW status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		applied = true
		return nil
	})
	if err != nil {
		return false, Report{}, err
	}
	return applied, out, nil
}

// ApplyAIClassificationTx applies an AI classification result and transitions SUBMITTED -> DISPATCHED
// ONLY if the report is still SUBMITTED and has not been manually classified by an admin
// (category_source IS NULL AND priority_source IS NULL) (schema-design.md §3 query 3 & backend-design.md §5.2).
// If an admin already classified or transitioned the report, applied=false is returned without overwriting.
func (r *Repository) ApplyAIClassificationTx(ctx context.Context, in AIClassificationTxInput, policy SLAPolicy) (bool, Report, error) {
	var applied bool
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var currentStatus string
		var catSource, prioSource *string
		var createdAt time.Time
		err := tx.QueryRow(ctx, `
			SELECT status, category_source, priority_source, created_at
			  FROM reports
			 WHERE id = $1
			   FOR UPDATE
		`, in.ReportID).Scan(&currentStatus, &catSource, &prioSource, &createdAt)
		if err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for ApplyAIClassification: %w", err)
		}

		// Anti-overwrite guard: late AI results must NEVER overwrite manual admin classifications or non-SUBMITTED states
		if currentStatus != StatusSubmitted || catSource != nil || prioSource != nil {
			rep, err := getReportWithQuerier(ctx, tx, in.ReportID, in.Now)
			if err != nil {
				return err
			}
			out = rep
			applied = false
			return nil
		}

		respDue, resDue := policy.DueDates(in.PriorityScore, createdAt)
		var updatedID string
		err = tx.QueryRow(ctx, `
			UPDATE reports
			   SET location_category = $2,
			       category_source = 'AI',
			       priority_score = $3,
			       priority_source = 'AI',
			       damage_summary = $4,
			       priority_reason = $5,
			       ai_status = 'COMPLETED',
			       status = 'DISPATCHED',
			       dispatched_at = $6,
			       response_due_at = $7,
			       resolution_due_at = $8,
			       updated_at = $6
			 WHERE id = $1
			   AND status = 'SUBMITTED'
			   AND category_source IS NULL
			   AND priority_source IS NULL
			RETURNING id
		`,
			in.ReportID, in.LocationCategory, in.PriorityScore,
			in.DamageSummary, in.PriorityReason, in.Now, respDue, resDue,
		).Scan(&updatedID)
		if err != nil {
			if database.IsNotFound(err) {
				rep, gErr := getReportWithQuerier(ctx, tx, in.ReportID, in.Now)
				if gErr != nil {
					return gErr
				}
				out = rep
				applied = false
				return nil
			}
			return fmt.Errorf("update report AI classification: %w", err)
		}

		fromSt := StatusSubmitted
		note := fmt.Sprintf("Klasifikasi AI selesai (%s, P%d) dan laporan diteruskan ke teknisi.", in.LocationCategory, in.PriorityScore)
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, in.ReportID, &fromSt, StatusDispatched, ActorSystem, &note, in.Now)
		if err != nil {
			return fmt.Errorf("insert AI dispatch status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, in.ReportID, in.Now)
		if err != nil {
			return err
		}
		out = rep
		applied = true
		return nil
	})
	if err != nil {
		return false, Report{}, err
	}
	return applied, out, nil
}

// AdminSetClassificationTx sets or overrides a report's location_category and priority_score by an ADMIN,
// recording structured audit entries in BOTH report_classification_changes and report_status_history,
// recalculating 24/7 calendar SLA deadlines from created_at, and releasing any active assignment if the
// category changed on an ASSIGNED or IN_PROGRESS report ([D-25], backend-design.md §7).
func (r *Repository) AdminSetClassificationTx(ctx context.Context, in AdminClassificationTxInput, policy SLAPolicy) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var currentStatus, currentAIStatus string
		var oldCat, oldCatSrc, oldPrioSrc *string
		var oldPrio *int
		var assignedTechID *string
		var createdAt time.Time
		var dispatchedAt *time.Time

		err := tx.QueryRow(ctx, `
			SELECT status, ai_status, location_category, category_source,
			       priority_score::integer, priority_source, assigned_technician_id,
			       created_at, dispatched_at
			  FROM reports
			 WHERE id = $1
			   FOR UPDATE
		`, in.ReportID).Scan(
			&currentStatus, &currentAIStatus, &oldCat, &oldCatSrc,
			&oldPrio, &oldPrioSrc, &assignedTechID,
			&createdAt, &dispatchedAt,
		)
		if err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for AdminSetClassification: %w", err)
		}

		if currentStatus == StatusCompleted || currentStatus == StatusRejected {
			return ErrInvalidTransition
		}

		// 1. Insert structured classification audit entry into report_classification_changes ([D-25])
		_, err = tx.Exec(ctx, `
			INSERT INTO report_classification_changes (
				report_id, old_location_category, new_location_category,
				old_priority_score, new_priority_score,
				old_category_source, old_priority_source,
				new_source, changed_by_user_id, reason, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'ADMIN', $8, $9, $10)
		`,
			in.ReportID, oldCat, in.LocationCategory,
			oldPrio, in.PriorityScore,
			oldCatSrc, oldPrioSrc,
			in.AdminUserID, in.Reason, in.Now,
		)
		if err != nil {
			return fmt.Errorf("insert report_classification_changes: %w", err)
		}

		respDue, resDue := policy.DueDates(in.PriorityScore, createdAt)
		newStatus := currentStatus
		newAIStatus := currentAIStatus
		newAssignedTechID := assignedTechID
		newDispatchedAt := dispatchedAt
		var historyNote string

		catChanged := oldCat == nil || *oldCat != in.LocationCategory

		switch currentStatus {
		case StatusNeedsReview:
			newStatus = StatusDispatched
			nowVal := in.Now
			newDispatchedAt = &nowVal
			if currentAIStatus == AIStatusPending || currentAIStatus == AIStatusProcessing {
				newAIStatus = AIStatusSkipped
			}
			historyNote = fmt.Sprintf("Klasifikasi manual admin (%s, P%d): %s", in.LocationCategory, in.PriorityScore, in.Reason)

		case StatusSubmitted:
			newStatus = StatusDispatched
			nowVal := in.Now
			newDispatchedAt = &nowVal
			newAIStatus = AIStatusSkipped
			historyNote = fmt.Sprintf("Klasifikasi manual admin mendahului AI (%s, P%d): %s", in.LocationCategory, in.PriorityScore, in.Reason)

		case StatusDispatched, StatusAssigned, StatusInProgress:
			if catChanged {
				// Release any active assignment when category changes ([D-25], backend-design.md §7.5)
				_, err := tx.Exec(ctx, `
					UPDATE report_assignments
					   SET released_at = $2,
					       release_reason = 'category reclassified by admin: ' || $3
					 WHERE report_id = $1
					   AND released_at IS NULL
				`, in.ReportID, in.Now, in.Reason)
				if err != nil {
					return fmt.Errorf("release active assignment on category change: %w", err)
				}
				newAssignedTechID = nil
				newStatus = StatusDispatched
				nowVal := in.Now
				newDispatchedAt = &nowVal
				oldCatStr := "NULL"
				if oldCat != nil {
					oldCatStr = *oldCat
				}
				historyNote = fmt.Sprintf("Kategori diubah %s -> %s (P%d): %s", oldCatStr, in.LocationCategory, in.PriorityScore, in.Reason)
			} else {
				oldPrioVal := 0
				if oldPrio != nil {
					oldPrioVal = *oldPrio
				}
				historyNote = fmt.Sprintf("Prioritas diubah P%d -> P%d (%s): %s", oldPrioVal, in.PriorityScore, in.LocationCategory, in.Reason)
			}
		default:
			return ErrInvalidTransition
		}

		if len(historyNote) > 500 {
			historyNote = historyNote[:500]
		}

		_, err = tx.Exec(ctx, `
			UPDATE reports
			   SET location_category = $2,
			       category_source = 'ADMIN',
			       priority_score = $3,
			       priority_source = 'ADMIN',
			       status = $4,
			       ai_status = $5,
			       assigned_technician_id = $6,
			       dispatched_at = $7,
			       response_due_at = $8,
			       resolution_due_at = $9,
			       updated_at = $10
			 WHERE id = $1
		`,
			in.ReportID, in.LocationCategory, in.PriorityScore,
			newStatus, newAIStatus, newAssignedTechID,
			newDispatchedAt, respDue, resDue, in.Now,
		)
		if err != nil {
			return fmt.Errorf("update report classification by admin: %w", err)
		}

		fromSt := currentStatus
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, in.ReportID, &fromSt, newStatus, ActorAdmin, &in.AdminUserID, &historyNote, in.Now)
		if err != nil {
			return fmt.Errorf("insert classification status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, in.ReportID, in.Now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}

// ClaimTx atomically claims a DISPATCHED report for technicianID inside a single transaction,
// locking the technician row (FOR SHARE), verifying active status and specialization match,
// updating reports, and inserting rows in report_assignments and report_status_history (backend-design.md §6).
func (r *Repository) ClaimTx(ctx context.Context, reportID string, technicianID string, via string, now time.Time) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// 1. Lock technician row (FOR SHARE) in canonical order (technicians -> reports -> report_assignments)
		var techSpec, techOnboarding string
		var techIsActive bool
		err := tx.QueryRow(ctx, `
			SELECT COALESCE(specialization, ''), is_active, onboarding_status
			  FROM technicians
			 WHERE id = $1
			   FOR SHARE
		`, strings.TrimSpace(technicianID)).Scan(&techSpec, &techIsActive, &techOnboarding)
		if err != nil {
			if database.IsNotFound(err) {
				return ErrTechnicianNotActive
			}
			return fmt.Errorf("lock technician for claim: %w", err)
		}
		if !techIsActive || techOnboarding != "ACTIVE" || !IsValidCategory(techSpec) {
			return ErrTechnicianNotActive
		}

		// 2. Atomic conditional UPDATE on reports checking status='DISPATCHED' AND location_category=techSpec
		var claimedReportID string
		err = tx.QueryRow(ctx, `
			UPDATE reports
			   SET status = 'ASSIGNED',
			       assigned_technician_id = $1,
			       assigned_at = $4,
			       updated_at = $4
			 WHERE id = $2
			   AND status = 'DISPATCHED'
			   AND location_category = $3
			RETURNING id
		`, technicianID, reportID, techSpec, now).Scan(&claimedReportID)
		if err != nil {
			if database.IsNotFound(err) {
				// Inspect actual report state to return accurate domain error (backend-design.md §6)
				var actualStatus string
				var actualCat *string
				inspectErr := tx.QueryRow(ctx, `
					SELECT status, location_category
					  FROM reports
					 WHERE id = $1
				`, reportID).Scan(&actualStatus, &actualCat)
				if inspectErr != nil {
					if database.IsNotFound(inspectErr) {
						return ErrReportNotFound
					}
					return fmt.Errorf("inspect report after failed claim: %w", inspectErr)
				}
				if actualCat != nil && *actualCat != techSpec {
					return ErrSpecializationMismatch
				}
				return ErrAlreadyClaimed
			}
			return fmt.Errorf("atomic claim update report: %w", err)
		}

		// 3. Insert active assignment row (guarded by partial unique index report_assignments_active_uq)
		_, err = tx.Exec(ctx, `
			INSERT INTO report_assignments (report_id, technician_id, assigned_at, via)
			VALUES ($1, $2, $3, $4)
		`, reportID, technicianID, now, via)
		if err != nil {
			if database.IsUniqueViolation(err) {
				return ErrAlreadyClaimed
			}
			return fmt.Errorf("insert report_assignments: %w", err)
		}

		// 4. Insert status history entry
		fromSt := StatusDispatched
		note := fmt.Sprintf("Tugas diambil oleh teknisi via %s.", via)
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_technician_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, reportID, &fromSt, StatusAssigned, ActorTechnician, &technicianID, &note, now)
		if err != nil {
			return fmt.Errorf("insert claim status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}

// StartWorkTx transitions a report from ASSIGNED to IN_PROGRESS by the currently assigned active technician.
func (r *Repository) StartWorkTx(ctx context.Context, reportID string, technicianID string, userID *string, now time.Time) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// 1. Lock technician FOR SHARE
		var techIsActive bool
		var techOnboarding string
		if err := tx.QueryRow(ctx, `
			SELECT is_active, onboarding_status FROM technicians WHERE id = $1 FOR SHARE
		`, technicianID).Scan(&techIsActive, &techOnboarding); err != nil {
			if database.IsNotFound(err) {
				return ErrTechnicianNotActive
			}
			return fmt.Errorf("lock technician for StartWork: %w", err)
		}
		if !techIsActive || techOnboarding != "ACTIVE" {
			return ErrTechnicianNotActive
		}

		// 2. Lock report FOR UPDATE
		var currentStatus string
		var assignedTechID *string
		if err := tx.QueryRow(ctx, `
			SELECT status, assigned_technician_id FROM reports WHERE id = $1 FOR UPDATE
		`, reportID).Scan(&currentStatus, &assignedTechID); err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for StartWork: %w", err)
		}
		if assignedTechID == nil || *assignedTechID != technicianID {
			return ErrForbiddenReportAccess
		}
		if currentStatus != StatusAssigned {
			return ErrInvalidTransition
		}

		// 3. Verify canonical active assignment row in report_assignments FOR SHARE
		var activeAssignedTechID string
		if err := tx.QueryRow(ctx, `
			SELECT technician_id FROM report_assignments
			 WHERE report_id = $1 AND released_at IS NULL FOR SHARE
		`, reportID).Scan(&activeAssignedTechID); err != nil || activeAssignedTechID != technicianID {
			return ErrForbiddenReportAccess
		}

		_, err := tx.Exec(ctx, `
			UPDATE reports
			   SET status = 'IN_PROGRESS',
			       started_at = $2,
			       updated_at = $2
			 WHERE id = $1
		`, reportID, now)
		if err != nil {
			return fmt.Errorf("update report to IN_PROGRESS: %w", err)
		}

		fromSt := StatusAssigned
		note := "Teknisi mulai mengerjakan perbaikan."
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, actor_technician_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, reportID, &fromSt, StatusInProgress, ActorTechnician, userID, &technicianID, &note, now)
		if err != nil {
			return fmt.Errorf("insert StartWork status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}

// CompleteTx transitions a report from IN_PROGRESS to COMPLETED by the assigned active technician,
// strictly requiring at least one AFTER photo attachment in report_attachments (backend-design.md §8).
func (r *Repository) CompleteTx(ctx context.Context, reportID string, technicianID string, userID *string, note string, now time.Time) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// 1. Lock technician FOR SHARE
		var techIsActive bool
		var techOnboarding string
		if err := tx.QueryRow(ctx, `
			SELECT is_active, onboarding_status FROM technicians WHERE id = $1 FOR SHARE
		`, technicianID).Scan(&techIsActive, &techOnboarding); err != nil {
			if database.IsNotFound(err) {
				return ErrTechnicianNotActive
			}
			return fmt.Errorf("lock technician for Complete: %w", err)
		}
		if !techIsActive || techOnboarding != "ACTIVE" {
			return ErrTechnicianNotActive
		}

		// 2. Lock report FOR UPDATE
		var currentStatus string
		var assignedTechID *string
		if err := tx.QueryRow(ctx, `
			SELECT status, assigned_technician_id FROM reports WHERE id = $1 FOR UPDATE
		`, reportID).Scan(&currentStatus, &assignedTechID); err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for Complete: %w", err)
		}
		if assignedTechID == nil || *assignedTechID != technicianID {
			return ErrForbiddenReportAccess
		}
		if currentStatus != StatusInProgress {
			return ErrInvalidTransition
		}

		// 3. Verify canonical active assignment row in report_assignments FOR SHARE
		var activeAssignedTechID string
		if err := tx.QueryRow(ctx, `
			SELECT technician_id FROM report_assignments
			 WHERE report_id = $1 AND released_at IS NULL FOR SHARE
		`, reportID).Scan(&activeAssignedTechID); err != nil || activeAssignedTechID != technicianID {
			return ErrForbiddenReportAccess
		}

		// 4. Require at least one AFTER photo attachment (backend-design.md §8)
		var afterCount int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM report_attachments WHERE report_id = $1 AND kind = 'AFTER'
		`, reportID).Scan(&afterCount); err != nil {
			return fmt.Errorf("count AFTER attachments: %w", err)
		}
		if afterCount == 0 {
			return ErrAfterPhotoRequired
		}

		_, err := tx.Exec(ctx, `
			UPDATE reports
			   SET status = 'COMPLETED',
			       completed_at = $2,
			       updated_at = $2
			 WHERE id = $1
		`, reportID, now)
		if err != nil {
			return fmt.Errorf("update report to COMPLETED: %w", err)
		}

		histNote := strings.TrimSpace(note)
		if histNote == "" {
			histNote = "Perbaikan selesai dengan bukti foto After."
		}
		if len(histNote) > 500 {
			histNote = histNote[:500]
		}
		fromSt := StatusInProgress
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, actor_technician_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, reportID, &fromSt, StatusCompleted, ActorTechnician, userID, &technicianID, &histNote, now)
		if err != nil {
			return fmt.Errorf("insert Complete status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}

// RejectTx transitions a report from SUBMITTED, NEEDS_REVIEW, or DISPATCHED to REJECTED by an ADMIN.
func (r *Repository) RejectTx(ctx context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var currentStatus, currentAIStatus string
		if err := tx.QueryRow(ctx, `
			SELECT status, ai_status FROM reports WHERE id = $1 FOR UPDATE
		`, reportID).Scan(&currentStatus, &currentAIStatus); err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for Reject: %w", err)
		}
		if !CanTransition(currentStatus, StatusRejected) {
			return ErrInvalidTransition
		}

		newAIStatus := currentAIStatus
		if newAIStatus == AIStatusPending || newAIStatus == AIStatusProcessing {
			newAIStatus = AIStatusSkipped
		}

		_, err := tx.Exec(ctx, `
			UPDATE reports
			   SET status = 'REJECTED',
			       ai_status = $2,
			       updated_at = $3
			 WHERE id = $1
		`, reportID, newAIStatus, now)
		if err != nil {
			return fmt.Errorf("update report to REJECTED: %w", err)
		}

		fromSt := currentStatus
		note := fmt.Sprintf("Laporan ditolak admin: %s", reason)
		if len(note) > 500 {
			note = note[:500]
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, reportID, &fromSt, StatusRejected, ActorAdmin, &adminUserID, &note, now)
		if err != nil {
			return fmt.Errorf("insert Reject status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}

// ReassignTx releases the active assignment on an ASSIGNED or IN_PROGRESS report and transitions it back to DISPATCHED.
func (r *Repository) ReassignTx(ctx context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var currentStatus string
		if err := tx.QueryRow(ctx, `
			SELECT status FROM reports WHERE id = $1 FOR UPDATE
		`, reportID).Scan(&currentStatus); err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for Reassign: %w", err)
		}
		if currentStatus != StatusAssigned && currentStatus != StatusInProgress {
			return ErrInvalidTransition
		}

		relReason := strings.TrimSpace(reason)
		if relReason == "" {
			relReason = "reassigned by admin"
		}
		_, err := tx.Exec(ctx, `
			UPDATE report_assignments
			   SET released_at = $2,
			       release_reason = $3
			 WHERE report_id = $1
			   AND released_at IS NULL
		`, reportID, now, relReason)
		if err != nil {
			return fmt.Errorf("release active assignment on Reassign: %w", err)
		}

		_, err = tx.Exec(ctx, `
			UPDATE reports
			   SET status = 'DISPATCHED',
			       assigned_technician_id = NULL,
			       assigned_at = NULL,
			       started_at = NULL,
			       dispatched_at = $2,
			       updated_at = $2
			 WHERE id = $1
		`, reportID, now)
		if err != nil {
			return fmt.Errorf("update report to DISPATCHED on Reassign: %w", err)
		}

		fromSt := currentStatus
		note := fmt.Sprintf("Assignment dilepas oleh admin: %s", relReason)
		if len(note) > 500 {
			note = note[:500]
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, reportID, &fromSt, StatusDispatched, ActorAdmin, &adminUserID, &note, now)
		if err != nil {
			return fmt.Errorf("insert Reassign status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}

// ReopenTx transitions a COMPLETED report back to DISPATCHED, releasing its active assignment and recording the reason.
func (r *Repository) ReopenTx(ctx context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error) {
	var out Report
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var currentStatus string
		if err := tx.QueryRow(ctx, `
			SELECT status FROM reports WHERE id = $1 FOR UPDATE
		`, reportID).Scan(&currentStatus); err != nil {
			if database.IsNotFound(err) {
				return ErrReportNotFound
			}
			return fmt.Errorf("lock report for Reopen: %w", err)
		}
		if currentStatus != StatusCompleted {
			return ErrInvalidTransition
		}

		_, err := tx.Exec(ctx, `
			UPDATE report_assignments
			   SET released_at = $2,
			       release_reason = 'reopened by admin: ' || $3
			 WHERE report_id = $1
			   AND released_at IS NULL
		`, reportID, now, reason)
		if err != nil {
			return fmt.Errorf("release assignment on Reopen: %w", err)
		}

		_, err = tx.Exec(ctx, `
			UPDATE reports
			   SET status = 'DISPATCHED',
			       assigned_technician_id = NULL,
			       assigned_at = NULL,
			       started_at = NULL,
			       completed_at = NULL,
			       dispatched_at = $2,
			       updated_at = $2
			 WHERE id = $1
		`, reportID, now)
		if err != nil {
			return fmt.Errorf("update report to DISPATCHED on Reopen: %w", err)
		}

		fromSt := StatusCompleted
		note := fmt.Sprintf("Laporan dibuka kembali oleh admin: %s", reason)
		if len(note) > 500 {
			note = note[:500]
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO report_status_history (
				report_id, from_status, to_status, actor_type, actor_user_id, note, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, reportID, &fromSt, StatusDispatched, ActorAdmin, &adminUserID, &note, now)
		if err != nil {
			return fmt.Errorf("insert Reopen status history: %w", err)
		}

		rep, err := getReportWithQuerier(ctx, tx, reportID, now)
		if err != nil {
			return err
		}
		out = rep
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return out, nil
}
