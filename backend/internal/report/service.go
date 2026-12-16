package report

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/internal/storage"
)

// Dispatcher enqueues outbox notifications after a report enters DISPATCHED.
// Errors are handled best-effort so notification failures never revert or corrupt report status.
type Dispatcher interface {
	EnqueueDispatched(ctx context.Context, rep Report) error
}

// EventNotifier is an optional extension implemented by dispatch.Service to enqueue
// AI_FAILED alerts, CRITICAL_REPORT (P5) alerts, and reporter IN_APP notifications.
type EventNotifier interface {
	EnqueueAIFailed(ctx context.Context, rep Report) error
	EnqueueCriticalReport(ctx context.Context, rep Report) error
	EnqueueReporterInApp(ctx context.Context, rep Report, eventType, title, message, dedupeSuffix string) error
}

// IncomingAttachment describes a BEFORE photo or video file stream submitted during report creation.
type IncomingAttachment struct {
	OriginalFilename string
	Reader           io.Reader
	DeclaredSize     int64
}

// CreateReportInput defines the parameters for a reporter submitting a new damage report.
// CategoryHint is optional; if supplied by a client, it is validated against CLASSROOM / PUBLIC_INFRASTRUCTURE
// (rejecting invalid categories with 400 VALIDATION_ERROR) while keeping reports.location_category NULL
// until AI or Admin classifies the report ([D-19]).
type CreateReportInput struct {
	Description  string
	CategoryHint *string
	LocationNote *string
	Latitude     *float64
	Longitude    *float64
	GPSAccuracyM *float32
	// Photos holds every BEFORE evidence file (photos and videos); at least one is required.
	Photos []IncomingAttachment
}

// LocationPatchInput defines the parameters for updating a report's location while in SUBMITTED or NEEDS_REVIEW.
type LocationPatchInput struct {
	ReportID     string
	LocationNote *string
	Latitude     *float64
	Longitude    *float64
	GPSAccuracyM *float32
}

// AdminClassificationInput defines the parameters for an admin setting or overriding classification ([D-25]).
type AdminClassificationInput struct {
	ReportID         string
	LocationCategory string
	PriorityScore    int
	Reason           string
}

// AIClassificationInput defines the parameters for applying an AI classification result.
type AIClassificationInput struct {
	ReportID         string
	LocationCategory string
	PriorityScore    int
	DamageSummary    string
	PriorityReason   string
}

// Service implements business rules, authorization, state machine transitions, and file storage compensation
// for the Report module.
type Service struct {
	store               Store
	fileStor            storage.Storage
	clk                 clock.Clock
	slaPolicy           SLAPolicy
	uploadMaxBytes      int64
	uploadVideoMaxBytes int64
	uploadMaxFiles      int
	dispatcher          Dispatcher
	logger              *slog.Logger
}

// NewService constructs a Report service.
func NewService(
	store Store,
	fileStor storage.Storage,
	clk clock.Clock,
	slaPolicy SLAPolicy,
	uploadMaxBytes int64,
	uploadMaxFiles int,
) *Service {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if uploadMaxBytes <= 0 {
		uploadMaxBytes = 5 * 1024 * 1024
	}
	if uploadMaxFiles <= 0 {
		uploadMaxFiles = 5
	}
	return &Service{
		store:               store,
		fileStor:            fileStor,
		clk:                 clk,
		slaPolicy:           slaPolicy.withDefaults(),
		uploadMaxBytes:      uploadMaxBytes,
		uploadVideoMaxBytes: attachment.DefaultVideoMaxBytes,
		uploadMaxFiles:      uploadMaxFiles,
	}
}

// WithVideoMaxBytes sets the per-video size limit for BEFORE evidence (ignored when <= 0) and returns s.
func (s *Service) WithVideoMaxBytes(n int64) *Service {
	if n > 0 {
		s.uploadVideoMaxBytes = n
	}
	return s
}

// WithDispatcher attaches a best-effort outbox dispatcher notified after DISPATCHED transitions commit.
func (s *Service) WithDispatcher(d Dispatcher, logger *slog.Logger) *Service {
	s.dispatcher = d
	s.logger = logger
	return s
}

func (s *Service) notifyDispatchedBestEffort(ctx context.Context, rep Report) {
	if s.dispatcher == nil || rep.Status != StatusDispatched {
		return
	}
	if err := s.dispatcher.EnqueueDispatched(ctx, rep); err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "dispatch outbox enqueue failed; report remains DISPATCHED",
			slog.String("report_id", rep.ID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *Service) eventNotifier() EventNotifier {
	if s.dispatcher == nil {
		return nil
	}
	n, _ := s.dispatcher.(EventNotifier)
	return n
}

func (s *Service) notifyAIFailedBestEffort(ctx context.Context, rep Report) {
	n := s.eventNotifier()
	if n == nil || rep.Status != StatusNeedsReview {
		return
	}
	if err := n.EnqueueAIFailed(ctx, rep); err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "AI_FAILED alert enqueue failed; report remains NEEDS_REVIEW",
			slog.String("report_id", rep.ID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *Service) notifyCriticalReportBestEffort(ctx context.Context, rep Report) {
	n := s.eventNotifier()
	if n == nil || rep.PriorityScore == nil || *rep.PriorityScore != 5 {
		return
	}
	if err := n.EnqueueCriticalReport(ctx, rep); err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "CRITICAL_REPORT alert enqueue failed; report status preserved",
			slog.String("report_id", rep.ID),
			slog.String("error", err.Error()),
		)
	}
}

func (s *Service) notifyReporterInAppBestEffort(ctx context.Context, rep Report, eventType, title, message, dedupeSuffix string) {
	n := s.eventNotifier()
	if n == nil || strings.TrimSpace(rep.ReporterID) == "" {
		return
	}
	if err := n.EnqueueReporterInApp(ctx, rep, eventType, title, message, dedupeSuffix); err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "reporter IN_APP notification enqueue failed; report status preserved",
			slog.String("report_id", rep.ID),
			slog.String("event_type", eventType),
			slog.String("error", err.Error()),
		)
	}
}

func eventStamp(rep Report) string {
	return fmt.Sprintf("%d", rep.UpdatedAt.UTC().UnixMicro())
}

// UploadVideoMaxBytes returns the configured per-video upload size limit in bytes.
func (s *Service) UploadVideoMaxBytes() int64 {
	return s.uploadVideoMaxBytes
}

// EvidencePolicy returns the media policy for BEFORE evidence submitted with a new report.
func (s *Service) EvidencePolicy() attachment.MediaPolicy {
	return attachment.MediaPolicy{
		ImageMaxBytes: s.uploadMaxBytes,
		VideoMaxBytes: s.uploadVideoMaxBytes,
		AllowVideo:    true,
	}
}

// UploadMaxBytes returns the configured per-file upload size limit in bytes.
func (s *Service) UploadMaxBytes() int64 {
	return s.uploadMaxBytes
}

// UploadMaxFiles returns the configured per-report attachment count limit per kind.
func (s *Service) UploadMaxFiles() int {
	return s.uploadMaxFiles
}

// Create validates the report input, streams and validates any BEFORE photo attachments via
// attachment.StreamValidateAndStore, and persists the report, attachment metadata, initial status history,
// and initial AI_ANALYSIS job inside a single database transaction.
// Reporter identity is always taken from caller (the authenticated session), never from client input.
// If any file validation or database transaction step fails, all written files are compensated (deleted).
func (s *Service) Create(ctx context.Context, caller auth.User, in CreateReportInput) (Report, error) {
	if caller.Role != auth.RoleReporter {
		return Report{}, ErrForbiddenReportAccess
	}

	desc := strings.TrimSpace(in.Description)
	var locNote *string
	if in.LocationNote != nil {
		trimmedNote := strings.TrimSpace(*in.LocationNote)
		if trimmedNote != "" {
			locNote = &trimmedNote
		}
	}

	var errs []httpx.FieldError
	if len(desc) < 10 || len(desc) > 2000 {
		errs = append(errs, httpx.FieldError{
			Field:   "description",
			Message: "deskripsi kerusakan wajib diisi antara 10 hingga 2000 karakter",
		})
	}
	if locNote != nil && len(*locNote) > 300 {
		errs = append(errs, httpx.FieldError{
			Field:   "location_note",
			Message: "catatan lokasi maksimal 300 karakter",
		})
	}

	hasLat := in.Latitude != nil
	hasLng := in.Longitude != nil
	if hasLat != hasLng {
		errs = append(errs, httpx.FieldError{
			Field:   "location",
			Message: "latitude dan longitude harus disertakan berpasangan",
		})
	}
	if hasLat && (*in.Latitude < -90 || *in.Latitude > 90) {
		errs = append(errs, httpx.FieldError{
			Field:   "latitude",
			Message: "latitude harus berada pada rentang -90 hingga 90",
		})
	}
	if hasLng && (*in.Longitude < -180 || *in.Longitude > 180) {
		errs = append(errs, httpx.FieldError{
			Field:   "longitude",
			Message: "longitude harus berada pada rentang -180 hingga 180",
		})
	}
	if in.GPSAccuracyM != nil && *in.GPSAccuracyM < 0 {
		errs = append(errs, httpx.FieldError{
			Field:   "gps_accuracy_m",
			Message: "gps_accuracy_m tidak boleh bernilai negatif",
		})
	}
	if !hasLat && locNote == nil {
		errs = append(errs, httpx.FieldError{
			Field:   "location_note",
			Message: "minimal salah satu dari koordinat GPS (latitude & longitude) atau location_note wajib diisi",
		})
	}
	if in.CategoryHint != nil && strings.TrimSpace(*in.CategoryHint) != "" {
		if !IsValidCategory(strings.TrimSpace(*in.CategoryHint)) {
			errs = append(errs, httpx.FieldError{
				Field:   "location_category",
				Message: "kategori laporan harus CLASSROOM atau PUBLIC_INFRASTRUCTURE",
			})
		}
	}
	if len(in.Photos) > s.uploadMaxFiles {
		return Report{}, attachment.ErrTooManyAttachments
	}
	if len(in.Photos) == 0 {
		errs = append(errs, httpx.FieldError{
			Field:   "evidence",
			Message: "minimal satu bukti foto atau video wajib dilampirkan",
		})
	}
	if len(errs) > 0 {
		return Report{}, &ValidationError{Fields: errs}
	}

	var storedKeys []string
	cleanupFiles := func() {
		for _, k := range storedKeys {
			_ = s.fileStor.Delete(context.Background(), k)
		}
	}

	attRecords := make([]attachment.CreateRecord, 0, len(in.Photos))
	callerID := caller.ID
	for _, photo := range in.Photos {
		verified, upErr := attachment.StreamValidateAndStoreMedia(
			ctx,
			s.fileStor,
			attachment.KindBefore,
			photo.Reader,
			s.EvidencePolicy(),
			photo.DeclaredSize,
		)
		if upErr != nil {
			cleanupFiles()
			return Report{}, upErr
		}
		storedKeys = append(storedKeys, verified.StorageKey)
		attRecords = append(attRecords, attachment.CreateRecord{
			Kind:             attachment.KindBefore,
			StorageKey:       verified.StorageKey,
			OriginalFilename: attachment.SanitizeOriginalFilename(photo.OriginalFilename),
			MimeType:         verified.MimeType,
			SizeBytes:        verified.SizeBytes,
			SHA256:           verified.SHA256,
			Source:           attachment.SourceWeb,
			UploadedByUserID: &callerID,
		})
	}

	created, err := s.store.CreateWithBeforeAttachmentsTx(ctx, CreateReportTxInput{
		ReporterID:   caller.ID,
		Description:  desc,
		LocationNote: locNote,
		Latitude:     in.Latitude,
		Longitude:    in.Longitude,
		GPSAccuracyM: in.GPSAccuracyM,
		Now:          s.clk.Now(),
		Attachments:  attRecords,
	})
	if err != nil {
		cleanupFiles()
		return Report{}, err
	}
	s.notifyReporterInAppBestEffort(
		ctx,
		created,
		"REPORT_CREATED",
		"Laporan diterima",
		fmt.Sprintf("Laporan %s telah diterima dan sedang dianalisis oleh sistem AI.", created.TicketCode),
		"created",
	)
	return created, nil
}

// GetByID returns a report detail if caller is authorized (owning REPORTER, ADMIN,
// or active TECHNICIAN who is assigned to the report or whose specialization matches a DISPATCHED report).
func (s *Service) GetByID(ctx context.Context, caller auth.User, reportID string) (Report, error) {
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	rep, err := s.store.GetByID(ctx, reportID, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	if err := s.authorizeView(ctx, caller, rep); err != nil {
		return Report{}, err
	}
	return rep, nil
}

// List returns a paginated list of reports scoped to caller's role (REPORTER sees only their own reports;
// ADMIN sees all reports with full filtering).
func (s *Service) List(ctx context.Context, caller auth.User, filter ListFilter) ([]Report, int, error) {
	switch caller.Role {
	case auth.RoleReporter:
		callerID := caller.ID
		filter.ReporterID = &callerID
	case auth.RoleAdmin:
		// Admin can view all reports
	default:
		return nil, 0, ErrForbiddenReportAccess
	}

	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.PageSize <= 0 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}

	var errs []httpx.FieldError
	if filter.Status != "" && !IsValidStatus(filter.Status) {
		errs = append(errs, httpx.FieldError{
			Field:   "status",
			Message: "filter status laporan tidak valid",
		})
	}
	if filter.AIStatus != "" && !IsValidAIStatus(filter.AIStatus) {
		errs = append(errs, httpx.FieldError{
			Field:   "ai_status",
			Message: "filter ai_status tidak valid",
		})
	}
	if filter.Category != "" && !IsValidCategory(filter.Category) {
		errs = append(errs, httpx.FieldError{
			Field:   "category",
			Message: "filter kategori harus CLASSROOM atau PUBLIC_INFRASTRUCTURE",
		})
	}
	if filter.Priority != nil && !IsValidPriority(*filter.Priority) {
		errs = append(errs, httpx.FieldError{
			Field:   "priority",
			Message: "filter prioritas harus berada pada rentang 1 hingga 5",
		})
	}
	if len(errs) > 0 {
		return nil, 0, &ValidationError{Fields: errs}
	}

	filter.Now = s.clk.Now()
	return s.store.List(ctx, filter)
}

// ListForTechnician returns tasks for the authenticated active technician:
// - scope="available" (default): DISPATCHED reports matching the technician's specialization
// - scope="mine": reports assigned to the technician
func (s *Service) ListForTechnician(ctx context.Context, caller auth.User, scope string, page, pageSize int) ([]Report, int, error) {
	if caller.Role != auth.RoleTechnician {
		return nil, 0, ErrForbiddenReportAccess
	}
	techID, spec, isActive, err := s.store.GetTechnicianAccessByUserID(ctx, caller.ID)
	if err != nil || !isActive || techID == "" {
		return nil, 0, ErrForbiddenReportAccess
	}

	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	filter := ListFilter{
		Page:     page,
		PageSize: pageSize,
		Now:      s.clk.Now(),
	}
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "mine":
		filter.AssignedTechnicianID = &techID
	case "available", "":
		filter.Status = StatusDispatched
		filter.Category = spec
	default:
		return nil, 0, &ValidationError{
			Fields: []httpx.FieldError{
				{Field: "scope", Message: "scope harus 'available' atau 'mine'"},
			},
		}
	}
	return s.store.List(ctx, filter)
}

// ListHistory returns the chronological status history of reportID if caller is authorized to view the report.
func (s *Service) ListHistory(ctx context.Context, caller auth.User, reportID string) ([]StatusHistoryEntry, error) {
	if _, err := s.GetByID(ctx, caller, reportID); err != nil {
		return nil, err
	}
	return s.store.ListHistory(ctx, reportID)
}

// ListClassificationChanges returns the classification change audit trail of reportID for an ADMIN ([D-25]).
func (s *Service) ListClassificationChanges(ctx context.Context, caller auth.User, reportID string) ([]ClassificationChangeEntry, error) {
	if caller.Role != auth.RoleAdmin {
		return nil, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return nil, ErrReportNotFound
	}
	if _, err := s.store.GetByID(ctx, reportID, s.clk.Now()); err != nil {
		return nil, err
	}
	return s.store.ListClassificationChanges(ctx, reportID)
}

// UpdateLocation updates the GPS coordinates or location note of a report owned by caller
// while the report is in SUBMITTED or NEEDS_REVIEW status.
func (s *Service) UpdateLocation(ctx context.Context, caller auth.User, in LocationPatchInput) (Report, error) {
	if caller.Role != auth.RoleReporter {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(in.ReportID) {
		return Report{}, ErrReportNotFound
	}

	var locNote *string
	if in.LocationNote != nil {
		trimmed := strings.TrimSpace(*in.LocationNote)
		if trimmed != "" {
			locNote = &trimmed
		}
	}

	var errs []httpx.FieldError
	if locNote != nil && len(*locNote) > 300 {
		errs = append(errs, httpx.FieldError{
			Field:   "location_note",
			Message: "catatan lokasi maksimal 300 karakter",
		})
	}
	hasLat := in.Latitude != nil
	hasLng := in.Longitude != nil
	if hasLat != hasLng {
		errs = append(errs, httpx.FieldError{
			Field:   "location",
			Message: "latitude dan longitude harus disertakan berpasangan",
		})
	}
	if hasLat && (*in.Latitude < -90 || *in.Latitude > 90) {
		errs = append(errs, httpx.FieldError{
			Field:   "latitude",
			Message: "latitude harus berada pada rentang -90 hingga 90",
		})
	}
	if hasLng && (*in.Longitude < -180 || *in.Longitude > 180) {
		errs = append(errs, httpx.FieldError{
			Field:   "longitude",
			Message: "longitude harus berada pada rentang -180 hingga 180",
		})
	}
	if in.GPSAccuracyM != nil && *in.GPSAccuracyM < 0 {
		errs = append(errs, httpx.FieldError{
			Field:   "gps_accuracy_m",
			Message: "gps_accuracy_m tidak boleh bernilai negatif",
		})
	}
	if !hasLat && locNote == nil {
		errs = append(errs, httpx.FieldError{
			Field:   "location_note",
			Message: "minimal salah satu dari koordinat GPS (latitude & longitude) atau location_note wajib diisi",
		})
	}
	if len(errs) > 0 {
		return Report{}, &ValidationError{Fields: errs}
	}

	return s.store.UpdateLocationTx(ctx, UpdateLocationInput{
		ReportID:     strings.TrimSpace(in.ReportID),
		ReporterID:   caller.ID,
		LocationNote: locNote,
		Latitude:     in.Latitude,
		Longitude:    in.Longitude,
		GPSAccuracyM: in.GPSAccuracyM,
		Now:          s.clk.Now(),
	})
}

// MarkNeedsReview transitions a SUBMITTED report to NEEDS_REVIEW when AI analysis fails,
// leaving location_category and priority_score NULL (no default priority 3) and setting review_due_at ([D-22]).
func (s *Service) MarkNeedsReview(ctx context.Context, reportID string, note string) (bool, Report, error) {
	applied, rep, err := s.store.MarkNeedsReviewTx(ctx, strings.TrimSpace(reportID), s.slaPolicy, note, s.clk.Now())
	if err != nil {
		return false, Report{}, err
	}
	if applied {
		s.notifyAIFailedBestEffort(ctx, rep)
		s.notifyReporterInAppBestEffort(
			ctx,
			rep,
			"STATUS_CHANGED",
			"Menunggu tinjauan admin",
			fmt.Sprintf("Laporan %s sedang menunggu peninjauan prioritas manual oleh Admin.", rep.TicketCode),
			"needs_review_"+eventStamp(rep),
		)
	}
	return applied, rep, nil
}

// ApplyAIClassification applies an AI classification result and transitions SUBMITTED -> DISPATCHED
// only if the report is still SUBMITTED and has not been manually classified by an admin.
func (s *Service) ApplyAIClassification(ctx context.Context, in AIClassificationInput) (bool, Report, error) {
	cat := strings.TrimSpace(in.LocationCategory)
	summary := strings.TrimSpace(in.DamageSummary)
	reason := strings.TrimSpace(in.PriorityReason)

	var errs []httpx.FieldError
	if !IsValidCategory(cat) {
		errs = append(errs, httpx.FieldError{
			Field:   "location_category",
			Message: "kategori lokasi harus CLASSROOM atau PUBLIC_INFRASTRUCTURE",
		})
	}
	if !IsValidPriority(in.PriorityScore) {
		errs = append(errs, httpx.FieldError{
			Field:   "priority_score",
			Message: "skor prioritas harus berada pada rentang 1 hingga 5",
		})
	}
	if summary == "" {
		errs = append(errs, httpx.FieldError{
			Field:   "damage_summary",
			Message: "ringkasan kerusakan tidak boleh kosong",
		})
	}
	if len(errs) > 0 {
		return false, Report{}, &ValidationError{Fields: errs}
	}

	applied, rep, err := s.store.ApplyAIClassificationTx(ctx, AIClassificationTxInput{
		ReportID:         strings.TrimSpace(in.ReportID),
		LocationCategory: cat,
		PriorityScore:    in.PriorityScore,
		DamageSummary:    summary,
		PriorityReason:   reason,
		Now:              s.clk.Now(),
	}, s.slaPolicy)
	if err != nil {
		return false, Report{}, err
	}
	if applied {
		s.notifyDispatchedBestEffort(ctx, rep)
		s.notifyCriticalReportBestEffort(ctx, rep)
		s.notifyReporterInAppBestEffort(
			ctx,
			rep,
			"REPORT_DISPATCHED",
			"Laporan diteruskan ke teknisi",
			fmt.Sprintf("Laporan %s telah diklasifikasikan dan diteruskan ke tim teknisi.", rep.TicketCode),
			"ai_dispatched_"+eventStamp(rep),
		)
	}
	return applied, rep, nil
}

// AdminSetClassification validates and applies a manual classification or AI override by an ADMIN ([D-25]).
func (s *Service) AdminSetClassification(ctx context.Context, caller auth.User, in AdminClassificationInput) (Report, error) {
	if caller.Role != auth.RoleAdmin {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(in.ReportID) {
		return Report{}, ErrReportNotFound
	}

	cat := strings.TrimSpace(in.LocationCategory)
	reason := strings.TrimSpace(in.Reason)

	var errs []httpx.FieldError
	if !IsValidCategory(cat) {
		errs = append(errs, httpx.FieldError{
			Field:   "location_category",
			Message: "kategori lokasi harus CLASSROOM atau PUBLIC_INFRASTRUCTURE",
		})
	}
	if !IsValidPriority(in.PriorityScore) {
		errs = append(errs, httpx.FieldError{
			Field:   "priority_score",
			Message: "skor prioritas harus berada pada rentang 1 hingga 5",
		})
	}
	if len(reason) < 3 || len(reason) > 500 {
		errs = append(errs, httpx.FieldError{
			Field:   "reason",
			Message: "alasan penetapan/koreksi klasifikasi wajib diisi (3–500 karakter)",
		})
	}
	if len(errs) > 0 {
		return Report{}, &ValidationError{Fields: errs}
	}

	rep, err := s.store.AdminSetClassificationTx(ctx, AdminClassificationTxInput{
		ReportID:         strings.TrimSpace(in.ReportID),
		AdminUserID:      caller.ID,
		LocationCategory: cat,
		PriorityScore:    in.PriorityScore,
		Reason:           reason,
		Now:              s.clk.Now(),
	}, s.slaPolicy)
	if err != nil {
		return Report{}, err
	}
	s.notifyDispatchedBestEffort(ctx, rep)
	s.notifyCriticalReportBestEffort(ctx, rep)
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"STATUS_CHANGED",
		"Klasifikasi ditetapkan admin",
		fmt.Sprintf("Admin telah menetapkan klasifikasi untuk laporan %s.", rep.TicketCode),
		"admin_classified_"+eventStamp(rep),
	)
	return rep, nil
}

// Claim atomically claims a DISPATCHED report for technicianID (used by both Web and Telegram flows).
func (s *Service) Claim(ctx context.Context, reportID string, technicianID string, via string) (Report, error) {
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	if !IsValidUUID(technicianID) {
		return Report{}, ErrTechnicianNotActive
	}
	if via != ViaTelegram && via != ViaWeb && via != ViaAdmin {
		via = ViaWeb
	}
	rep, err := s.store.ClaimTx(ctx, strings.TrimSpace(reportID), strings.TrimSpace(technicianID), via, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	claimMsg := fmt.Sprintf("Laporan %s telah diambil oleh teknisi dan menunggu pengerjaan.", rep.TicketCode)
	if strings.TrimSpace(rep.AssignedTechnicianName) != "" {
		claimMsg = fmt.Sprintf("Laporan %s telah diambil oleh teknisi %s.", rep.TicketCode, strings.TrimSpace(rep.AssignedTechnicianName))
	}
	s.notifyReporterInAppBestEffort(ctx, rep, "REPORT_CLAIMED", "Laporan diambil teknisi", claimMsg, "claimed_"+eventStamp(rep))
	return rep, nil
}

// ClaimByUser looks up the authenticated technician's profile and atomically claims reportID via WEB.
func (s *Service) ClaimByUser(ctx context.Context, caller auth.User, reportID string) (Report, error) {
	if caller.Role != auth.RoleTechnician {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	techID, _, isActive, err := s.store.GetTechnicianAccessByUserID(ctx, caller.ID)
	if err != nil {
		return Report{}, err
	}
	if !isActive || techID == "" {
		return Report{}, ErrTechnicianNotActive
	}
	return s.Claim(ctx, reportID, techID, ViaWeb)
}

// StartWorkByUser transitions an ASSIGNED report to IN_PROGRESS for the authenticated assigned technician.
func (s *Service) StartWorkByUser(ctx context.Context, caller auth.User, reportID string) (Report, error) {
	if caller.Role != auth.RoleTechnician {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	techID, _, isActive, err := s.store.GetTechnicianAccessByUserID(ctx, caller.ID)
	if err != nil {
		return Report{}, err
	}
	if !isActive || techID == "" {
		return Report{}, ErrTechnicianNotActive
	}
	uid := caller.ID
	rep, err := s.store.StartWorkTx(ctx, strings.TrimSpace(reportID), techID, &uid, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"STATUS_CHANGED",
		"Perbaikan sedang dikerjakan",
		fmt.Sprintf("Teknisi mulai mengerjakan perbaikan untuk laporan %s.", rep.TicketCode),
		"in_progress_"+eventStamp(rep),
	)
	return rep, nil
}

// CompleteByUser transitions an IN_PROGRESS report to COMPLETED for the authenticated assigned technician,
// rejecting the operation with ErrAfterPhotoRequired if no AFTER photo exists.
func (s *Service) CompleteByUser(ctx context.Context, caller auth.User, reportID string, note string) (Report, error) {
	if caller.Role != auth.RoleTechnician {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	techID, _, isActive, err := s.store.GetTechnicianAccessByUserID(ctx, caller.ID)
	if err != nil {
		return Report{}, err
	}
	if !isActive || techID == "" {
		return Report{}, ErrTechnicianNotActive
	}
	uid := caller.ID
	rep, err := s.store.CompleteTx(ctx, strings.TrimSpace(reportID), techID, &uid, note, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"REPORT_COMPLETED",
		"Perbaikan selesai",
		fmt.Sprintf("Perbaikan untuk laporan %s telah selesai beserta bukti foto After.", rep.TicketCode),
		"completed_"+eventStamp(rep),
	)
	return rep, nil
}

// StartWorkByTechnician transitions ASSIGNED -> IN_PROGRESS for a Telegram-only technician (no web account).
// Activity, onboarding, and assignee checks run under row locks inside StartWorkTx.
func (s *Service) StartWorkByTechnician(ctx context.Context, technicianID string, reportID string) (Report, error) {
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	if !IsValidUUID(technicianID) {
		return Report{}, ErrTechnicianNotActive
	}
	rep, err := s.store.StartWorkTx(ctx, strings.TrimSpace(reportID), strings.TrimSpace(technicianID), nil, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"STATUS_CHANGED",
		"Perbaikan sedang dikerjakan",
		fmt.Sprintf("Teknisi mulai mengerjakan perbaikan untuk laporan %s.", rep.TicketCode),
		"in_progress_"+eventStamp(rep),
	)
	return rep, nil
}

// CompleteByTechnician transitions IN_PROGRESS -> COMPLETED for a Telegram-only technician,
// returning ErrAfterPhotoRequired when no AFTER photo has been committed yet.
func (s *Service) CompleteByTechnician(ctx context.Context, technicianID string, reportID string) (Report, error) {
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	if !IsValidUUID(technicianID) {
		return Report{}, ErrTechnicianNotActive
	}
	rep, err := s.store.CompleteTx(ctx, strings.TrimSpace(reportID), strings.TrimSpace(technicianID), nil, "Perbaikan selesai dengan bukti foto After (Telegram).", s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"REPORT_COMPLETED",
		"Perbaikan selesai",
		fmt.Sprintf("Perbaikan untuk laporan %s telah selesai beserta bukti foto After.", rep.TicketCode),
		"completed_"+eventStamp(rep),
	)
	return rep, nil
}

// GetForTechnician returns a report if the (already verified active) technician is its current assignee,
// or the report is DISPATCHED in the technician's specialization. Same rule as authorizeView for web technicians.
func (s *Service) GetForTechnician(ctx context.Context, technicianID string, specialization string, reportID string) (Report, error) {
	if !IsValidUUID(reportID) || !IsValidUUID(technicianID) {
		return Report{}, ErrReportNotFound
	}
	rep, err := s.store.GetByID(ctx, reportID, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	if rep.AssignedTechnicianID != nil && *rep.AssignedTechnicianID == technicianID &&
		(rep.Status == StatusAssigned || rep.Status == StatusInProgress) {
		if ok, err := s.store.HasActiveAssignment(ctx, rep.ID, technicianID); err == nil && ok {
			return rep, nil
		}
	}
	if rep.Status == StatusDispatched && rep.LocationCategory != nil && *rep.LocationCategory == specialization {
		return rep, nil
	}
	return Report{}, ErrForbiddenReportAccess
}

// ListActiveForTechnician returns the technician's ASSIGNED and IN_PROGRESS reports.
func (s *Service) ListActiveForTechnician(ctx context.Context, technicianID string) ([]Report, error) {
	if !IsValidUUID(technicianID) {
		return nil, ErrTechnicianNotActive
	}
	tid := strings.TrimSpace(technicianID)
	all, _, err := s.store.List(ctx, ListFilter{AssignedTechnicianID: &tid, Page: 1, PageSize: 100, Now: s.clk.Now()})
	if err != nil {
		return nil, err
	}
	active := make([]Report, 0, len(all))
	for _, r := range all {
		if r.Status == StatusAssigned || r.Status == StatusInProgress {
			active = append(active, r)
		}
	}
	return active, nil
}

// RejectByAdmin transitions a SUBMITTED, NEEDS_REVIEW, or DISPATCHED report to REJECTED with a mandatory reason.
func (s *Service) RejectByAdmin(ctx context.Context, caller auth.User, reportID string, reason string) (Report, error) {
	if caller.Role != auth.RoleAdmin {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	trimmedReason := strings.TrimSpace(reason)
	if len(trimmedReason) < 3 || len(trimmedReason) > 500 {
		return Report{}, &ValidationError{
			Fields: []httpx.FieldError{
				{Field: "reason", Message: "alasan penolakan laporan wajib diisi (3–500 karakter)"},
			},
		}
	}
	rep, err := s.store.RejectTx(ctx, strings.TrimSpace(reportID), caller.ID, trimmedReason, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"STATUS_CHANGED",
		"Laporan ditolak",
		fmt.Sprintf("Laporan %s ditolak oleh Admin.", rep.TicketCode),
		"rejected_"+eventStamp(rep),
	)
	return rep, nil
}

// ReassignByAdmin releases the active assignment on an ASSIGNED or IN_PROGRESS report and returns it to DISPATCHED.
func (s *Service) ReassignByAdmin(ctx context.Context, caller auth.User, reportID string, reason string) (Report, error) {
	if caller.Role != auth.RoleAdmin {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	rep, err := s.store.ReassignTx(ctx, strings.TrimSpace(reportID), caller.ID, strings.TrimSpace(reason), s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyDispatchedBestEffort(ctx, rep)
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"STATUS_CHANGED",
		"Laporan dijadwalkan ulang",
		fmt.Sprintf("Admin mengalihkan ulang laporan %s agar diambil teknisi tersedia.", rep.TicketCode),
		"reassigned_"+eventStamp(rep),
	)
	return rep, nil
}

// ReopenByAdmin transitions a COMPLETED report back to DISPATCHED with a mandatory reason.
func (s *Service) ReopenByAdmin(ctx context.Context, caller auth.User, reportID string, reason string) (Report, error) {
	if caller.Role != auth.RoleAdmin {
		return Report{}, ErrForbiddenReportAccess
	}
	if !IsValidUUID(reportID) {
		return Report{}, ErrReportNotFound
	}
	trimmedReason := strings.TrimSpace(reason)
	if len(trimmedReason) < 3 || len(trimmedReason) > 500 {
		return Report{}, &ValidationError{
			Fields: []httpx.FieldError{
				{Field: "reason", Message: "alasan pembukaan kembali laporan wajib diisi (3–500 karakter)"},
			},
		}
	}
	rep, err := s.store.ReopenTx(ctx, strings.TrimSpace(reportID), caller.ID, trimmedReason, s.clk.Now())
	if err != nil {
		return Report{}, err
	}
	s.notifyDispatchedBestEffort(ctx, rep)
	s.notifyReporterInAppBestEffort(
		ctx,
		rep,
		"STATUS_CHANGED",
		"Laporan dibuka kembali",
		fmt.Sprintf("Admin membuka kembali laporan %s untuk penanganan lanjutan.", rep.TicketCode),
		"reopened_"+eventStamp(rep),
	)
	return rep, nil
}

func (s *Service) authorizeView(ctx context.Context, caller auth.User, rep Report) error {
	switch caller.Role {
	case auth.RoleAdmin:
		return nil
	case auth.RoleReporter:
		if rep.ReporterID == caller.ID {
			return nil
		}
		return ErrForbiddenReportAccess
	case auth.RoleTechnician:
		techID, spec, isActive, err := s.store.GetTechnicianAccessByUserID(ctx, caller.ID)
		if err != nil || !isActive {
			return ErrForbiddenReportAccess
		}
		// Assigned technician (verified against both reports.assigned_technician_id and report_assignments)
		if rep.AssignedTechnicianID != nil && *rep.AssignedTechnicianID == techID &&
			(rep.Status == StatusAssigned || rep.Status == StatusInProgress || rep.Status == StatusCompleted) {
			hasActive, err := s.store.HasActiveAssignment(ctx, rep.ID, techID)
			if err == nil && hasActive {
				return nil
			}
		}
		// Available DISPATCHED task matching the technician's specialization (api-design.md §2)
		if rep.Status == StatusDispatched && rep.LocationCategory != nil && *rep.LocationCategory == spec {
			return nil
		}
		return ErrForbiddenReportAccess
	default:
		return ErrForbiddenReportAccess
	}
}
