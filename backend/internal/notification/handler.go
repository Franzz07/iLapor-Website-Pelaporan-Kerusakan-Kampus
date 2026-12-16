package notification

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/httpx"
)

// InAppStore defines the strictly user-scoped inbox operations used by the HTTP handler.
type InAppStore interface {
	ListInAppByUser(ctx context.Context, userID string, unreadOnly bool, page, pageSize int) (items []Notification, total int, unreadCount int, err error)
	MarkInAppRead(ctx context.Context, id, userID string) (Notification, error)
}

// InAppItem is the public API representation of a user's in-app notification ([D-16]).
type InAppItem struct {
	ID         string     `json:"id"`
	ReportID   *string    `json:"report_id,omitempty"`
	EventType  string     `json:"event_type"`
	TicketCode string     `json:"ticket_code,omitempty"`
	Title      string     `json:"title"`
	Message    string     `json:"message"`
	Status     string     `json:"report_status,omitempty"`
	ReadAt     *time.Time `json:"read_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// InAppPayload is the structured JSON payload stored in notifications.payload for IN_APP entries.
type InAppPayload struct {
	TicketCode   string `json:"ticket_code,omitempty"`
	Title        string `json:"title"`
	Message      string `json:"message"`
	ReportStatus string `json:"report_status,omitempty"`
}

// Handler serves GET /api/v1/notifications and POST /api/v1/notifications/{id}/read.
type Handler struct {
	store   InAppStore
	authSvc *auth.Service
	logger  *slog.Logger
}

// NewHandler constructs an in-app notification HTTP handler.
func NewHandler(store InAppStore, authSvc *auth.Service, logger *slog.Logger) *Handler {
	return &Handler{
		store:   store,
		authSvc: authSvc,
		logger:  logger,
	}
}

// RegisterRoutes mounts authenticated user-scoped in-app notification endpoints.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	reqAuth := func(fn http.HandlerFunc) http.Handler {
		return auth.RequireAuth(h.authSvc, fn)
	}
	mux.Handle("GET /api/v1/notifications", reqAuth(h.handleList))
	mux.Handle("POST /api/v1/notifications/{id}/read", reqAuth(h.handleMarkRead))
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
	unreadOnly := strings.EqualFold(strings.TrimSpace(q.Get("unread_only")), "true")

	rows, total, unreadCount, err := h.store.ListInAppByUser(r.Context(), caller.ID, unreadOnly, page, pageSize)
	if err != nil {
		if h.logger != nil {
			h.logger.ErrorContext(r.Context(), "list in-app notifications failed",
				slog.String("request_id", httpx.RequestID(r.Context())),
				slog.String("error", err.Error()),
			)
		}
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal memuat daftar notifikasi.", nil)
		return
	}

	items := make([]InAppItem, 0, len(rows))
	for _, n := range rows {
		items = append(items, toInAppItem(n))
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": items,
		"meta": map[string]any{
			"page":         page,
			"page_size":    pageSize,
			"total":        total,
			"unread_count": unreadCount,
		},
	})
}

func (h *Handler) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	caller, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !isUUIDLike(id) {
		httpx.WriteError(w, r, http.StatusNotFound, "NOT_FOUND", "Notifikasi tidak ditemukan.", nil)
		return
	}

	updated, err := h.store.MarkInAppRead(r.Context(), id, caller.ID)
	if err != nil {
		if errors.Is(err, ErrNotificationNotFound) {
			httpx.WriteError(w, r, http.StatusNotFound, "NOT_FOUND", "Notifikasi tidak ditemukan.", nil)
			return
		}
		if h.logger != nil {
			h.logger.ErrorContext(r.Context(), "mark in-app notification read failed",
				slog.String("request_id", httpx.RequestID(r.Context())),
				slog.String("error", err.Error()),
			)
		}
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal menandai notifikasi telah dibaca.", nil)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": toInAppItem(updated),
	})
}

func toInAppItem(n Notification) InAppItem {
	var p InAppPayload
	_ = json.Unmarshal(n.Payload, &p)
	title := strings.TrimSpace(p.Title)
	if title == "" {
		title = "Pembaruan Laporan"
	}
	return InAppItem{
		ID:         n.ID,
		ReportID:   n.ReportID,
		EventType:  n.EventType,
		TicketCode: p.TicketCode,
		Title:      title,
		Message:    strings.TrimSpace(p.Message),
		Status:     p.ReportStatus,
		ReadAt:     n.ReadAt,
		CreatedAt:  n.CreatedAt,
	}
}

func parsePositiveInt(raw string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func isUUIDLike(raw string) bool {
	if len(raw) != 36 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
