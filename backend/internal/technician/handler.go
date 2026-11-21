package technician

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/httpx"
)

const maxTechnicianBodyBytes = 16 * 1024

// Handler serves /api/v1/admin/technicians* and /api/v1/technician/profile endpoints.
type Handler struct {
	svc     *Service
	authSvc *auth.Service
	logger  *slog.Logger
}

// NewHandler constructs a Technician HTTP handler.
func NewHandler(svc *Service, authSvc *auth.Service, logger *slog.Logger) *Handler {
	return &Handler{
		svc:     svc,
		authSvc: authSvc,
		logger:  logger,
	}
}

// RegisterRoutes mounts the admin and technician profile routes onto mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	adminOnly := auth.RequireRole(h.authSvc, auth.RoleAdmin)
	techOnly := auth.RequireRole(h.authSvc, auth.RoleTechnician)

	mux.Handle("POST /api/v1/admin/technicians", adminOnly(http.HandlerFunc(h.handleAdminCreate)))
	mux.Handle("GET /api/v1/admin/technicians", adminOnly(http.HandlerFunc(h.handleAdminList)))
	mux.Handle("GET /api/v1/admin/technicians/{id}", adminOnly(http.HandlerFunc(h.handleAdminGetByID)))
	mux.Handle("PATCH /api/v1/admin/technicians/{id}", adminOnly(http.HandlerFunc(h.handleAdminUpdate)))
	mux.Handle("PATCH /api/v1/admin/technicians/{id}/status", adminOnly(http.HandlerFunc(h.handleAdminSetStatus)))

	mux.Handle("GET /api/v1/technician/profile", techOnly(http.HandlerFunc(h.handleTechGetOwnProfile)))
	mux.Handle("PATCH /api/v1/technician/profile", techOnly(http.HandlerFunc(h.handleTechUpdateOwnProfile)))
}

type adminCreateRequest struct {
	UserID         *string `json:"user_id"`
	Email          *string `json:"email"`
	Password       *string `json:"password"`
	FullName       string  `json:"full_name"`
	Specialization string  `json:"specialization"`
	IsActive       *bool   `json:"is_active"`
}

func (h *Handler) handleAdminCreate(w http.ResponseWriter, r *http.Request) {
	var req adminCreateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	tech, err := h.svc.CreateByAdmin(r.Context(), AdminCreateInput{
		UserID:         req.UserID,
		Email:          req.Email,
		Password:       req.Password,
		FullName:       req.FullName,
		Specialization: req.Specialization,
		IsActive:       req.IsActive,
	})
	if err != nil {
		h.writeDomainError(w, r, "create technician failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"data": tech,
	})
}

func (h *Handler) handleAdminList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := parsePositiveInt(q.Get("page"), 1)
	pageSize := parsePositiveInt(q.Get("page_size"), 20)
	if pageSize > 100 {
		pageSize = 100
	}

	var isActiveFilter *bool
	if rawActive := strings.TrimSpace(q.Get("is_active")); rawActive != "" {
		b, err := strconv.ParseBool(rawActive)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Parameter is_active harus true atau false.", []httpx.FieldError{
				{Field: "is_active", Message: "harus bernilai boolean true atau false"},
			})
			return
		}
		isActiveFilter = &b
	}

	filter := ListFilter{
		Specialization: strings.TrimSpace(q.Get("specialization")),
		IsActive:       isActiveFilter,
		Page:           page,
		PageSize:       pageSize,
	}

	list, total, err := h.svc.List(r.Context(), filter)
	if err != nil {
		h.writeDomainError(w, r, "list technicians failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": list,
		"meta": map[string]any{
			"page":      filter.Page,
			"page_size": filter.PageSize,
			"total":     total,
		},
	})
}

func (h *Handler) handleAdminGetByID(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tech, err := h.svc.GetByID(r.Context(), id)
	if err != nil {
		h.writeDomainError(w, r, "get technician by id failed", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": tech,
	})
}

type adminUpdateRequest struct {
	FullName       *string `json:"full_name"`
	Specialization *string `json:"specialization"`
	IsActive       *bool   `json:"is_active"`
}

func (h *Handler) handleAdminUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req adminUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	tech, err := h.svc.UpdateByAdmin(r.Context(), id, AdminUpdateInput{
		FullName:       req.FullName,
		Specialization: req.Specialization,
		IsActive:       req.IsActive,
	})
	if err != nil {
		h.writeDomainError(w, r, "admin update technician failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": tech,
	})
}

type adminStatusRequest struct {
	IsActive *bool `json:"is_active"`
}

func (h *Handler) handleAdminSetStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req adminStatusRequest
	if err := decodeJSON(w, r, &req); err != nil || req.IsActive == nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Field is_active wajib diisi.", []httpx.FieldError{
			{Field: "is_active", Message: "wajib diisi (true atau false)"},
		})
		return
	}

	tech, err := h.svc.SetActiveByAdmin(r.Context(), id, *req.IsActive)
	if err != nil {
		h.writeDomainError(w, r, "admin set technician status failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": tech,
	})
}

func (h *Handler) handleTechGetOwnProfile(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	tech, err := h.svc.GetByUserID(r.Context(), caller.ID)
	if err != nil {
		h.writeDomainError(w, r, "get own technician profile failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": tech,
	})
}

type techSelfUpdateRequest struct {
	FullName       string  `json:"full_name"`
	Specialization *string `json:"specialization"`
	IsActive       *bool   `json:"is_active"`
}

func (h *Handler) handleTechUpdateOwnProfile(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	var req techSelfUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	tech, err := h.svc.UpdateOwnProfile(r.Context(), caller.ID, SelfUpdateInput{
		FullName:                req.FullName,
		AttemptedSpecialization: req.Specialization,
		AttemptedIsActive:       req.IsActive,
	})
	if err != nil {
		h.writeDomainError(w, r, "update own technician profile failed", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": tech,
	})
}

func (h *Handler) writeDomainError(w http.ResponseWriter, r *http.Request, logMsg string, err error) {
	var valErr *ValidationError
	switch {
	case errors.As(err, &valErr):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Input data teknisi tidak valid.", valErr.Fields)
	case errors.Is(err, ErrInvalidSpecialization):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Spesialisasi teknisi tidak valid.", []httpx.FieldError{
			{Field: "specialization", Message: "harus CLASSROOM atau PUBLIC_INFRASTRUCTURE"},
		})
	case errors.Is(err, ErrInvalidUserRoleForTechnician):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "User yang ditautkan harus memiliki role TECHNICIAN.", []httpx.FieldError{
			{Field: "user_id", Message: "role user bukan TECHNICIAN"},
		})
	case errors.Is(err, ErrUserNotFound):
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "User yang ditautkan tidak ditemukan.", []httpx.FieldError{
			{Field: "user_id", Message: "user_id tidak ditemukan"},
		})
	case errors.Is(err, ErrTechnicianAlreadyExists):
		httpx.WriteError(w, r, http.StatusConflict, "TECHNICIAN_ALREADY_EXISTS", "Profil teknisi untuk user tersebut sudah ada.", nil)
	case errors.Is(err, auth.ErrEmailTaken):
		httpx.WriteError(w, r, http.StatusConflict, "EMAIL_TAKEN", "Email akun teknisi sudah terdaftar.", nil)
	case errors.Is(err, ErrTechnicianNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, "NOT_FOUND", "Profil teknisi tidak ditemukan.", nil)
	case errors.Is(err, ErrForbiddenSelfModification):
		httpx.WriteError(w, r, http.StatusForbidden, "FORBIDDEN", "Teknisi tidak diizinkan mengubah spesialisasi atau status aktif sendiri.", nil)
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
	r.Body = http.MaxBytesReader(w, r.Body, maxTechnicianBodyBytes)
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
