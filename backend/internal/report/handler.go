package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/httpx"
)

const (
	maxReportJSONBytes     = 64 * 1024
	multipartOverheadBytes = 1024 * 1024
)

// Handler serves /api/v1/reports*, /api/v1/admin/reports*, and /api/v1/technician/tasks* endpoints.
type Handler struct {
	svc     *Service
	authSvc *auth.Service
	logger  *slog.Logger
}

// NewHandler constructs a Report HTTP handler.
func NewHandler(svc *Service, authSvc *auth.Service, logger *slog.Logger) *Handler {
	return &Handler{
		svc:     svc,
		authSvc: authSvc,
		logger:  logger,
	}
}

// RegisterRoutes mounts the report, admin report, and technician task routes onto mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	reqAuth := func(fn http.HandlerFunc) http.Handler {
		return auth.RequireAuth(h.authSvc, fn)
	}
	reporterOnly := auth.RequireRole(h.authSvc, auth.RoleReporter)
	adminOnly := auth.RequireRole(h.authSvc, auth.RoleAdmin)
	techOnly := auth.RequireRole(h.authSvc, auth.RoleTechnician)

	// Reporter & general report routes
	mux.Handle("POST /api/v1/reports", reporterOnly(http.HandlerFunc(h.handleCreate)))
	mux.Handle("GET /api/v1/reports", reqAuth(h.handleList))
	mux.Handle("GET /api/v1/reports/{id}", reqAuth(h.handleGetByID))
	mux.Handle("GET /api/v1/reports/{id}/history", reqAuth(h.handleListHistory))
	mux.Handle("PATCH /api/v1/reports/{id}/location", reporterOnly(http.HandlerFunc(h.handleUpdateLocation)))

	// Admin report routes
	mux.Handle("GET /api/v1/admin/reports", adminOnly(http.HandlerFunc(h.handleList)))
	mux.Handle("GET /api/v1/admin/reports/{id}", adminOnly(http.HandlerFunc(h.handleGetByID)))
	mux.Handle("PATCH /api/v1/admin/reports/{id}/classification", adminOnly(http.HandlerFunc(h.handleAdminSetClassification)))
	mux.Handle("GET /api/v1/admin/reports/{id}/classification-changes", adminOnly(http.HandlerFunc(h.handleListClassificationChanges)))
	mux.Handle("POST /api/v1/admin/reports/{id}/reject", adminOnly(http.HandlerFunc(h.handleAdminReject)))
	mux.Handle("POST /api/v1/admin/reports/{id}/reassign", adminOnly(http.HandlerFunc(h.handleAdminReassign)))
	mux.Handle("POST /api/v1/admin/reports/{id}/reopen", adminOnly(http.HandlerFunc(h.handleAdminReopen)))

	// Technician task routes (list available/mine, claim, start, complete)
	mux.Handle("GET /api/v1/technician/tasks", techOnly(http.HandlerFunc(h.handleTechListTasks)))
	mux.Handle("POST /api/v1/technician/tasks/{id}/claim", techOnly(http.HandlerFunc(h.handleTechClaim)))
	mux.Handle("POST /api/v1/technician/tasks/{id}/start", techOnly(http.HandlerFunc(h.handleTechStart)))
	mux.Handle("POST /api/v1/technician/tasks/{id}/complete", techOnly(http.HandlerFunc(h.handleTechComplete)))
}

type createReportJSONRequest struct {
	Description      string   `json:"description"`
	LocationCategory *string  `json:"location_category"`
	Category         *string  `json:"category"`
	LocationNote     *string  `json:"location_note"`
	Latitude         *float64 `json:"latitude"`
	Longitude        *float64 `json:"longitude"`
	GPSAccuracyM     *float32 `json:"gps_accuracy_m"`
}

func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var in CreateReportInput
	var err error

	if strings.HasPrefix(ct, "multipart/form-data") {
		var cleanup func()
		in, cleanup, err = h.parseMultipartCreate(w, r)
		defer cleanup()
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				httpx.WriteError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Ukuran file melebihi batas maksimum.", nil)
				return
			}
			h.writeReportError(w, r, "parse multipart report failed", err)
			return
		}
	} else {
		var req createReportJSONRequest
		if decErr := decodeJSON(w, r, &req); decErr != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
			return
		}
		catHint := req.LocationCategory
		if catHint == nil {
			catHint = req.Category
		}
		in = CreateReportInput{
			Description:  req.Description,
			CategoryHint: catHint,
			LocationNote: req.LocationNote,
			Latitude:     req.Latitude,
			Longitude:    req.Longitude,
			GPSAccuracyM: req.GPSAccuracyM,
		}
	}

	created, err := h.svc.Create(r.Context(), caller, in)
	if err != nil {
		h.writeReportError(w, r, "create report failed", err)
		return
	}

	w.Header().Set("Location", "/api/v1/reports/"+created.ID)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"data": created,
	})
}

// parseMultipartCreate reads report fields and evidence files. Each file is spooled to a private temp file
// (bounded by the largest per-file limit) so videos never sit in RAM and later form fields stay readable.
// The returned cleanup closes and removes every temp file and must always be called.
func (h *Handler) parseMultipartCreate(w http.ResponseWriter, r *http.Request) (CreateReportInput, func(), error) {
	policy := h.svc.EvidencePolicy()
	maxRequestBytes := int64(h.svc.UploadMaxFiles())*policy.LargestMaxBytes() + multipartOverheadBytes
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)

	var spooled []*os.File
	cleanup := func() {
		for _, f := range spooled {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
		spooled = nil
	}

	mr, err := r.MultipartReader()
	if err != nil {
		return CreateReportInput{}, cleanup, &ValidationError{
			Fields: []httpx.FieldError{{Field: "body", Message: "request multipart/form-data tidak valid"}},
		}
	}

	var declaredSize int64
	if rawExpected := strings.TrimSpace(r.Header.Get("X-Expected-File-Size")); rawExpected != "" {
		parsedSize, parseErr := strconv.ParseInt(rawExpected, 10, 64)
		if parseErr != nil || parsedSize <= 0 {
			return CreateReportInput{}, cleanup, attachment.ErrMetadataMismatch
		}
		declaredSize = parsedSize
	}

	var in CreateReportInput
	var fieldErrs []httpx.FieldError

	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			return CreateReportInput{}, cleanup, partErr
		}

		formName := part.FormName()
		rawFilename := extractRawFilename(part)

		if rawFilename != "" || attachment.IsEvidenceFormField(formName) {
			if len(in.Photos) >= h.svc.UploadMaxFiles() {
				_ = part.Close()
				return CreateReportInput{}, cleanup, attachment.ErrTooManyAttachments
			}
			tmp, tmpErr := os.CreateTemp("", "ilapor-evidence-*")
			if tmpErr != nil {
				_ = part.Close()
				return CreateReportInput{}, cleanup, fmt.Errorf("%w: create spool file: %v", attachment.ErrStorageFailure, tmpErr)
			}
			spooled = append(spooled, tmp)
			// Copy at most largest+1 bytes; StreamValidateAndStoreMedia applies the exact per-type limit.
			_, copyErr := io.Copy(tmp, io.LimitReader(part, policy.LargestMaxBytes()+1))
			_ = part.Close()
			if copyErr != nil {
				return CreateReportInput{}, cleanup, copyErr
			}
			if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr != nil {
				return CreateReportInput{}, cleanup, fmt.Errorf("%w: rewind spool file: %v", attachment.ErrStorageFailure, seekErr)
			}
			in.Photos = append(in.Photos, IncomingAttachment{
				OriginalFilename: rawFilename,
				Reader:           tmp,
				DeclaredSize:     declaredSize,
			})
			continue
		}

		valBytes, readErr := io.ReadAll(io.LimitReader(part, 8192))
		_ = part.Close()
		if readErr != nil {
			return CreateReportInput{}, cleanup, readErr
		}
		val := strings.TrimSpace(string(valBytes))

		switch formName {
		case "description":
			in.Description = val
		case "location_category", "category":
			if val != "" {
				v := val
				in.CategoryHint = &v
			}
		case "location_note":
			if val != "" {
				v := val
				in.LocationNote = &v
			}
		case "latitude":
			if val != "" {
				f, pErr := strconv.ParseFloat(val, 64)
				if pErr != nil {
					fieldErrs = append(fieldErrs, httpx.FieldError{Field: "latitude", Message: "latitude harus berupa angka desimal"})
				} else {
					in.Latitude = &f
				}
			}
		case "longitude":
			if val != "" {
				f, pErr := strconv.ParseFloat(val, 64)
				if pErr != nil {
					fieldErrs = append(fieldErrs, httpx.FieldError{Field: "longitude", Message: "longitude harus berupa angka desimal"})
				} else {
					in.Longitude = &f
				}
			}
		case "gps_accuracy_m":
			if val != "" {
				f, pErr := strconv.ParseFloat(val, 32)
				if pErr != nil {
					fieldErrs = append(fieldErrs, httpx.FieldError{Field: "gps_accuracy_m", Message: "gps_accuracy_m harus berupa angka"})
				} else {
					f32 := float32(f)
					in.GPSAccuracyM = &f32
				}
			}
		}
	}

	if len(fieldErrs) > 0 {
		return CreateReportInput{}, cleanup, &ValidationError{Fields: fieldErrs}
	}
	return in, cleanup, nil
}

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	q := r.URL.Query()
	page := parsePositiveInt(q.Get("page"), 1)
	pageSize := parsePositiveInt(q.Get("page_size"), 20)
	if pageSize > 100 {
		pageSize = 100
	}

	category := strings.TrimSpace(q.Get("category"))
	if category == "" {
		category = strings.TrimSpace(q.Get("location_category"))
	}

	var priority *int
	rawPrio := strings.TrimSpace(q.Get("priority"))
	if rawPrio == "" {
		rawPrio = strings.TrimSpace(q.Get("priority_score"))
	}
	if rawPrio != "" {
		p, err := strconv.Atoi(rawPrio)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Parameter prioritas tidak valid.", []httpx.FieldError{
				{Field: "priority", Message: "harus berupa angka bulat 1 hingga 5"},
			})
			return
		}
		priority = &p
	}

	var fromTime, toTime *time.Time
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format parameter 'from' harus RFC3339.", nil)
			return
		}
		fromTime = &t
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format parameter 'to' harus RFC3339.", nil)
			return
		}
		toTime = &t
	}

	var slaBreached *bool
	if rawBreach := strings.TrimSpace(q.Get("sla_breached")); rawBreach != "" {
		b, err := strconv.ParseBool(rawBreach)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Parameter sla_breached harus true atau false.", nil)
			return
		}
		slaBreached = &b
	}

	filter := ListFilter{
		Status:      strings.TrimSpace(q.Get("status")),
		AIStatus:    strings.TrimSpace(q.Get("ai_status")),
		Category:    category,
		Priority:    priority,
		Query:       strings.TrimSpace(q.Get("q")),
		From:        fromTime,
		To:          toTime,
		SLABreached: slaBreached,
		Page:        page,
		PageSize:    pageSize,
	}

	list, total, err := h.svc.List(r.Context(), caller, filter)
	if err != nil {
		h.writeReportError(w, r, "list reports failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": list,
		"meta": map[string]any{
			"page":      page,
			"page_size": pageSize,
			"total":     total,
		},
	})
}

func (h *Handler) handleGetByID(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	rep, err := h.svc.GetByID(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		h.writeReportError(w, r, "get report detail failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": rep,
	})
}

func (h *Handler) handleListHistory(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	history, err := h.svc.ListHistory(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		h.writeReportError(w, r, "list report history failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": history,
	})
}

type updateLocationRequest struct {
	LocationNote *string  `json:"location_note"`
	Latitude     *float64 `json:"latitude"`
	Longitude    *float64 `json:"longitude"`
	GPSAccuracyM *float32 `json:"gps_accuracy_m"`
}

func (h *Handler) handleUpdateLocation(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	var req updateLocationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	rep, err := h.svc.UpdateLocation(r.Context(), caller, LocationPatchInput{
		ReportID:     r.PathValue("id"),
		LocationNote: req.LocationNote,
		Latitude:     req.Latitude,
		Longitude:    req.Longitude,
		GPSAccuracyM: req.GPSAccuracyM,
	})
	if err != nil {
		h.writeReportError(w, r, "update report location failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": rep,
	})
}

type adminClassificationRequest struct {
	LocationCategory string `json:"location_category"`
	PriorityScore    int    `json:"priority_score"`
	Reason           string `json:"reason"`
}

func (h *Handler) handleAdminSetClassification(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	var req adminClassificationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	rep, err := h.svc.AdminSetClassification(r.Context(), caller, AdminClassificationInput{
		ReportID:         r.PathValue("id"),
		LocationCategory: req.LocationCategory,
		PriorityScore:    req.PriorityScore,
		Reason:           req.Reason,
	})
	if err != nil {
		h.writeReportError(w, r, "admin set classification failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": rep,
	})
}

func (h *Handler) handleListClassificationChanges(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	changes, err := h.svc.ListClassificationChanges(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		h.writeReportError(w, r, "list classification changes failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": changes,
	})
}

type reasonRequest struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
}

func (h *Handler) handleAdminReject(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	var req reasonRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}
	rep, err := h.svc.RejectByAdmin(r.Context(), caller, r.PathValue("id"), req.Reason)
	if err != nil {
		h.writeReportError(w, r, "admin reject report failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": rep})
}

func (h *Handler) handleAdminReassign(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	var req reasonRequest
	_ = decodeJSON(w, r, &req)
	rep, err := h.svc.ReassignByAdmin(r.Context(), caller, r.PathValue("id"), req.Reason)
	if err != nil {
		h.writeReportError(w, r, "admin reassign report failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": rep})
}

func (h *Handler) handleAdminReopen(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	var req reasonRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}
	rep, err := h.svc.ReopenByAdmin(r.Context(), caller, r.PathValue("id"), req.Reason)
	if err != nil {
		h.writeReportError(w, r, "admin reopen report failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": rep})
}

func (h *Handler) handleTechListTasks(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	q := r.URL.Query()
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "available"
	}
	page := parsePositiveInt(q.Get("page"), 1)
	pageSize := parsePositiveInt(q.Get("page_size"), 20)
	if pageSize > 100 {
		pageSize = 100
	}

	list, total, err := h.svc.ListForTechnician(r.Context(), caller, scope, page, pageSize)
	if err != nil {
		h.writeReportError(w, r, "technician list tasks failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": list,
		"meta": map[string]any{
			"page":      page,
			"page_size": pageSize,
			"total":     total,
		},
	})
}

func (h *Handler) handleTechClaim(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	rep, err := h.svc.ClaimByUser(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		h.writeReportError(w, r, "technician claim task failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": rep})
}

func (h *Handler) handleTechStart(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	rep, err := h.svc.StartWorkByUser(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		h.writeReportError(w, r, "technician start task failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": rep})
}

func (h *Handler) handleTechComplete(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	var req reasonRequest
	_ = decodeJSON(w, r, &req)
	note := strings.TrimSpace(req.Note)
	if note == "" {
		note = strings.TrimSpace(req.Reason)
	}
	rep, err := h.svc.CompleteByUser(r.Context(), caller, r.PathValue("id"), note)
	if err != nil {
		h.writeReportError(w, r, "technician complete task failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": rep})
}

func (h *Handler) writeReportError(w http.ResponseWriter, r *http.Request, logMsg string, err error) {
	var valErr *ValidationError
	switch {
	case errors.As(err, &valErr):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Input laporan tidak valid.", valErr.Fields)
	case errors.Is(err, attachment.ErrEmptyFile), errors.Is(err, attachment.ErrUnsupportedFileType),
		errors.Is(err, attachment.ErrFileTooLarge), errors.Is(err, attachment.ErrMetadataMismatch),
		errors.Is(err, attachment.ErrVideoNotAllowed):
		status, code, msg, _ := attachment.MapUploadError(err, h.svc.UploadMaxBytes(), h.svc.UploadVideoMaxBytes())
		httpx.WriteError(w, r, status, code, msg, nil)
	case errors.Is(err, attachment.ErrTooManyAttachments):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", fmt.Sprintf("Jumlah bukti foto/video melebihi batas maksimum %d file per laporan.", h.svc.UploadMaxFiles()), nil)
	case errors.Is(err, ErrSpecializationMismatch):
		httpx.WriteError(w, r, http.StatusForbidden, "SPECIALIZATION_MISMATCH", "Tugas ini bukan untuk spesialisasi Anda.", nil)
	case errors.Is(err, ErrForbiddenReportAccess), errors.Is(err, ErrTechnicianNotActive):
		httpx.WriteError(w, r, http.StatusForbidden, "FORBIDDEN", "Anda tidak memiliki izin untuk mengakses atau mengubah laporan ini.", nil)
	case errors.Is(err, ErrReportNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, "NOT_FOUND", "Laporan tidak ditemukan.", nil)
	case errors.Is(err, ErrAlreadyClaimed):
		httpx.WriteError(w, r, http.StatusConflict, "ALREADY_CLAIMED", "Tugas sudah diambil teknisi lain atau tidak lagi tersedia.", nil)
	case errors.Is(err, ErrAfterPhotoRequired):
		httpx.WriteError(w, r, http.StatusConflict, "AFTER_PHOTO_REQUIRED", "Unggah foto After sebelum menyelesaikan laporan.", nil)
	case errors.Is(err, ErrInvalidTransition):
		httpx.WriteError(w, r, http.StatusConflict, "INVALID_TRANSITION", "Perubahan status laporan tidak diizinkan dari status saat ini.", nil)
	default:
		h.logger.ErrorContext(r.Context(), logMsg,
			slog.String("request_id", httpx.RequestID(r.Context())),
			slog.String("error", err.Error()),
		)
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan internal pada server.", nil)
	}
}

func parsePositiveInt(raw string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxReportJSONBytes)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

func extractRawFilename(part *multipart.Part) string {
	cd := part.Header.Get("Content-Disposition")
	if _, params, err := mime.ParseMediaType(cd); err == nil {
		if fn, ok := params["filename"]; ok && fn != "" {
			return fn
		}
	}
	return part.FileName()
}
