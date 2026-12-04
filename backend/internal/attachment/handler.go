package attachment

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/httpx"
)

const multipartOverheadBytes = 1024 * 1024 // 1 MB overhead for multipart headers/boundaries

// Handler serves attachment upload, list, download, and delete endpoints.
type Handler struct {
	svc     *Service
	authSvc *auth.Service
	logger  *slog.Logger
}

// NewHandler constructs an Attachment HTTP handler.
func NewHandler(svc *Service, authSvc *auth.Service, logger *slog.Logger) *Handler {
	return &Handler{
		svc:     svc,
		authSvc: authSvc,
		logger:  logger,
	}
}

// RegisterRoutes mounts the attachment routes onto mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	reqAuth := func(fn http.HandlerFunc) http.Handler {
		return auth.RequireAuth(h.authSvc, fn)
	}

	mux.Handle("POST /api/v1/reports/{id}/attachments/before", reqAuth(h.handleUploadBefore))
	mux.Handle("POST /api/v1/reports/{id}/attachments/after", reqAuth(h.handleUploadAfter))
	mux.Handle("POST /api/v1/technician/tasks/{id}/after-photos", reqAuth(h.handleUploadAfter))
	mux.Handle("POST /api/v1/reports/{id}/attachments", reqAuth(h.handleUploadByRole))

	mux.Handle("GET /api/v1/reports/{id}/attachments", reqAuth(h.handleList))
	mux.Handle("GET /api/v1/reports/{id}/attachments/{attachmentId}", reqAuth(h.handleDownload))
	mux.Handle("DELETE /api/v1/reports/{id}/attachments/{attachmentId}", reqAuth(h.handleDelete))
}

func (h *Handler) handleUploadBefore(w http.ResponseWriter, r *http.Request) {
	h.handleUpload(w, r, KindBefore)
}

func (h *Handler) handleUploadAfter(w http.ResponseWriter, r *http.Request) {
	h.handleUpload(w, r, KindAfter)
}

func (h *Handler) handleUploadByRole(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	if caller.Role == auth.RoleTechnician {
		h.handleUpload(w, r, KindAfter)
		return
	}
	h.handleUpload(w, r, KindBefore)
}

func (h *Handler) handleUpload(w http.ResponseWriter, r *http.Request, kind string) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	reportID := strings.TrimSpace(r.PathValue("id"))
	if reportID == "" {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "ID laporan tidak valid.", nil)
		return
	}

	// Enforce hard request body limit (maxFiles * largest per-file limit for kind + multipart overhead) so
	// manipulated Content-Length headers cannot flood memory or disk.
	maxRequestBytes := int64(h.svc.MaxFiles())*h.svc.PolicyFor(kind).LargestMaxBytes() + multipartOverheadBytes
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)

	mr, err := r.MultipartReader()
	if err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Request harus berupa multipart/form-data yang valid.", nil)
		return
	}

	var declaredSize int64
	if rawExpected := strings.TrimSpace(r.Header.Get("X-Expected-File-Size")); rawExpected != "" {
		parsedSize, parseErr := strconv.ParseInt(rawExpected, 10, 64)
		if parseErr != nil || parsedSize <= 0 {
			httpx.WriteError(w, r, http.StatusBadRequest, "INVALID_FILE", "Header X-Expected-File-Size tidak valid.", nil)
			return
		}
		declaredSize = parsedSize
	}

	var uploaded []Attachment
	foundFilePart := false

	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(partErr, &maxBytesErr) {
				httpx.WriteError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Ukuran file melebihi batas maksimum.", nil)
				return
			}
			httpx.WriteError(w, r, http.StatusBadRequest, "INVALID_FILE", "Gagal membaca bagian multipart file.", nil)
			return
		}

		formName := part.FormName()
		if !IsEvidenceFormField(formName) {
			_ = part.Close()
			continue
		}
		foundFilePart = true

		upIn := UploadInput{
			ReportID:         reportID,
			OriginalFilename: extractRawFilename(part),
			Reader:           part,
			DeclaredSize:     declaredSize,
		}

		var att Attachment
		var upErr error
		if kind == KindAfter {
			att, upErr = h.svc.UploadAfter(r.Context(), caller, upIn)
		} else {
			att, upErr = h.svc.UploadBefore(r.Context(), caller, upIn)
		}
		_ = part.Close()

		if upErr != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(upErr, &maxBytesErr) {
				httpx.WriteError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Ukuran file melebihi batas maksimum.", nil)
				return
			}
			h.writeAttachmentError(w, r, "upload attachment failed", upErr)
			return
		}
		uploaded = append(uploaded, att)
	}

	if !foundFilePart || len(uploaded) == 0 {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "File bukti wajib disertakan pada field 'photos' atau 'videos'.", []httpx.FieldError{
			{Field: "file", Message: "file wajib diunggah"},
		})
		return
	}

	if len(uploaded) == 1 {
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{
			"data": uploaded[0],
		})
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"data": uploaded,
	})
}

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	reportID := strings.TrimSpace(r.PathValue("id"))

	list, err := h.svc.ListByReport(r.Context(), caller, reportID)
	if err != nil {
		h.writeAttachmentError(w, r, "list attachments failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": list,
	})
}

func (h *Handler) handleDownload(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	reportID := strings.TrimSpace(r.PathValue("id"))
	attachmentID := strings.TrimSpace(r.PathValue("attachmentId"))

	att, content, err := h.svc.Open(r.Context(), caller, reportID, attachmentID)
	if err != nil {
		h.writeAttachmentError(w, r, "download attachment failed", err)
		return
	}
	defer content.Close()

	safeName := SafeDownloadFilename(att.ID, att.MimeType)
	w.Header().Set("Content-Type", att.MimeType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", safeName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	// ServeContent handles Range requests, which browsers need to seek and play videos.
	http.ServeContent(w, r, safeName, att.CreatedAt, content)
}

func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	reportID := strings.TrimSpace(r.PathValue("id"))
	attachmentID := strings.TrimSpace(r.PathValue("attachmentId"))

	if err := h.svc.Delete(r.Context(), caller, reportID, attachmentID); err != nil {
		h.writeAttachmentError(w, r, "delete attachment failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": map[string]string{"status": "deleted"},
	})
}

func (h *Handler) writeAttachmentError(w http.ResponseWriter, r *http.Request, logMsg string, err error) {
	if status, code, msg, ok := MapUploadError(err, h.svc.MaxBytes(), h.svc.VideoMaxBytes()); ok {
		httpx.WriteError(w, r, status, code, msg, nil)
		return
	}
	switch {
	case errors.Is(err, ErrTooManyAttachments):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Jumlah bukti foto/video untuk laporan ini telah mencapai batas maksimum.", nil)
	case errors.Is(err, ErrLastEvidence):
		httpx.WriteError(w, r, http.StatusConflict, "LAST_EVIDENCE", "Laporan wajib memiliki minimal satu bukti foto atau video.", nil)
	case errors.Is(err, ErrForbiddenReportAccess):
		httpx.WriteError(w, r, http.StatusForbidden, "FORBIDDEN", "Anda tidak memiliki akses terhadap lampiran laporan ini.", nil)
	case errors.Is(err, ErrReportNotFound), errors.Is(err, ErrAttachmentNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, "NOT_FOUND", "Laporan atau lampiran tidak ditemukan.", nil)
	default:
		h.logger.ErrorContext(r.Context(), logMsg,
			slog.String("request_id", httpx.RequestID(r.Context())),
			slog.String("error", err.Error()),
		)
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal memproses lampiran.", nil)
	}
}

// IsEvidenceFormField reports whether a multipart field name carries a photo or video evidence file.
func IsEvidenceFormField(name string) bool {
	switch name {
	case "file", "photo", "photos", "video", "videos":
		return true
	}
	return false
}

// MapUploadError converts file validation errors into an HTTP status, error code, and user-facing message.
// It is shared by the attachment and report handlers so both endpoints answer identically.
func MapUploadError(err error, imageMaxBytes, videoMaxBytes int64) (int, string, string, bool) {
	switch {
	case errors.Is(err, ErrEmptyFile):
		return http.StatusBadRequest, "INVALID_FILE", "File yang diunggah kosong.", true
	case errors.Is(err, ErrVideoNotAllowed):
		return http.StatusBadRequest, "INVALID_FILE", "Bukti hasil perbaikan hanya boleh berupa foto (JPEG, PNG, atau WebP).", true
	case errors.Is(err, ErrUnsupportedFileType):
		return http.StatusBadRequest, "INVALID_FILE", "Format file tidak didukung. Foto: JPEG, PNG, WebP. Video: MP4, WebM.", true
	case errors.Is(err, ErrVideoTooLarge):
		return http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", fmt.Sprintf("Ukuran video melebihi batas %s.", formatMB(videoMaxBytes)), true
	case errors.Is(err, ErrImageTooLarge):
		return http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", fmt.Sprintf("Ukuran foto melebihi batas %s.", formatMB(imageMaxBytes)), true
	case errors.Is(err, ErrFileTooLarge):
		return http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Ukuran file melebihi batas maksimum.", true
	case errors.Is(err, ErrMetadataMismatch):
		return http.StatusBadRequest, "INVALID_FILE", "Metadata file tidak sesuai dengan isi file sebenarnya.", true
	}
	return 0, "", "", false
}

func formatMB(n int64) string {
	const mb = 1024 * 1024
	if n%mb == 0 {
		return strconv.FormatInt(n/mb, 10) + " MB"
	}
	return strconv.FormatFloat(float64(n)/mb, 'f', 1, 64) + " MB"
}

// extractRawFilename reads the raw filename parameter from Content-Disposition before Go's Part.FileName()
// strips directory prefixes, so SanitizeOriginalFilename handles any traversal characters uniformly.
func extractRawFilename(part *multipart.Part) string {
	cd := part.Header.Get("Content-Disposition")
	if _, params, err := mime.ParseMediaType(cd); err == nil {
		if fn, ok := params["filename"]; ok && fn != "" {
			return fn
		}
	}
	return part.FileName()
}
