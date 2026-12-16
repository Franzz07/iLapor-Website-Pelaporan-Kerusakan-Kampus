package sla

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/httpx"
)

// SummaryReader provides the 24/7 SLA compliance summary for GET /api/v1/admin/sla/summary.
type SummaryReader interface {
	Summary(ctx context.Context, from, to *time.Time) (Summary, error)
}

// Handler serves Admin-only SLA summary HTTP endpoints.
type Handler struct {
	reader  SummaryReader
	authSvc *auth.Service
	logger  *slog.Logger
}

// NewHandler constructs an Admin SLA HTTP handler.
func NewHandler(reader SummaryReader, authSvc *auth.Service, logger *slog.Logger) *Handler {
	return &Handler{
		reader:  reader,
		authSvc: authSvc,
		logger:  logger,
	}
}

// RegisterRoutes mounts GET /api/v1/admin/sla/summary restricted strictly to ADMIN.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	reqAdmin := func(fn http.HandlerFunc) http.Handler {
		return auth.RequireRole(h.authSvc, auth.RoleAdmin)(fn)
	}
	mux.Handle("GET /api/v1/admin/sla/summary", reqAdmin(h.handleSummary))
}

func (h *Handler) handleSummary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var fields []httpx.FieldError

	var fromPtr, toPtr *time.Time
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		t, err := parseQueryTime(raw, false)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: "from", Message: "Format tanggal 'from' harus RFC3339 atau YYYY-MM-DD."})
		} else {
			fromPtr = &t
		}
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		t, err := parseQueryTime(raw, true)
		if err != nil {
			fields = append(fields, httpx.FieldError{Field: "to", Message: "Format tanggal 'to' harus RFC3339 atau YYYY-MM-DD."})
		} else {
			toPtr = &t
		}
	}
	if fromPtr != nil && toPtr != nil && fromPtr.After(*toPtr) {
		fields = append(fields, httpx.FieldError{Field: "from", Message: "Tanggal 'from' tidak boleh lebih besar dari 'to'."})
	}
	if len(fields) > 0 {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Parameter filter SLA tidak valid.", fields)
		return
	}

	summary, err := h.reader.Summary(r.Context(), fromPtr, toPtr)
	if err != nil {
		if h.logger != nil {
			h.logger.ErrorContext(r.Context(), "load admin SLA summary failed",
				slog.String("request_id", httpx.RequestID(r.Context())),
				slog.String("error", err.Error()),
			)
		}
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal memuat ringkasan SLA.", nil)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": summary,
	})
}

func parseQueryTime(raw string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		return t.Add(24*time.Hour - time.Nanosecond), nil
	}
	return t, nil
}
