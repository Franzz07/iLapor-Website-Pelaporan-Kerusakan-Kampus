package dispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/technician"
)

// DispatchPayload is stored in notifications.payload for REPORT_DISPATCHED events.
// It contains operational facility damage fields only (no reporter PII and no "saran pemeriksaan awal").
type DispatchPayload struct {
	ReportID         string   `json:"report_id"`
	TicketCode       string   `json:"ticket_code"`
	LocationCategory string   `json:"location_category"`
	PriorityScore    int      `json:"priority_score"`
	DamageSummary    string   `json:"damage_summary"`
	Description      string   `json:"description"`
	LocationNote     string   `json:"location_note,omitempty"`
	Latitude         *float64 `json:"latitude,omitempty"`
	Longitude        *float64 `json:"longitude,omitempty"`
	MapsURL          string   `json:"maps_url,omitempty"`
	ResponseDueAt    *string  `json:"response_due_at,omitempty"`
	BeforePhotoKey   string   `json:"before_photo_key,omitempty"`
	BeforePhotoMime  string   `json:"before_photo_mime,omitempty"`
}

// GroupLookup resolves the active Telegram group configured for a specialization.
type GroupLookup interface {
	GetActiveTelegramGroupForSpecialization(ctx context.Context, specialization string) (technician.TelegramGroup, error)
}

// OutboxEnqueuer inserts idempotent outbox notifications.
type OutboxEnqueuer interface {
	Enqueue(ctx context.Context, in notification.EnqueueInput) (bool, notification.Notification, error)
}

// Service routes DISPATCHED reports to the active Telegram group matching location_category
// via the PostgreSQL notification outbox.
type Service struct {
	groups GroupLookup
	outbox OutboxEnqueuer
	logger *slog.Logger
}

// NewService constructs a report dispatch service.
func NewService(groups GroupLookup, outbox OutboxEnqueuer, logger *slog.Logger) *Service {
	return &Service{
		groups: groups,
		outbox: outbox,
		logger: logger,
	}
}

// EnqueueDispatched builds a privacy-safe REPORT_DISPATCHED outbox notification for the active
// Telegram group matching rep.LocationCategory. If no active group is configured yet, it logs a
// warning and returns nil so report status transitions never fail.
func (s *Service) EnqueueDispatched(ctx context.Context, rep report.Report) error {
	if s == nil || s.groups == nil || s.outbox == nil {
		return nil
	}
	if rep.Status != report.StatusDispatched || rep.LocationCategory == nil || rep.PriorityScore == nil {
		return nil
	}
	category := strings.TrimSpace(*rep.LocationCategory)
	if !technician.IsValidSpecialization(category) {
		return nil
	}

	group, err := s.groups.GetActiveTelegramGroupForSpecialization(ctx, category)
	if err != nil {
		if errors.Is(err, technician.ErrTelegramGroupNotFound) {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "no active telegram group configured for specialization; skipping dispatch enqueue",
					slog.String("report_id", rep.ID),
					slog.String("specialization", category),
				)
			}
			return nil
		}
		return fmt.Errorf("lookup active telegram group for %s: %w", category, err)
	}

	payload := BuildDispatchPayload(rep)
	var dispatchedStamp int64
	if rep.DispatchedAt != nil {
		dispatchedStamp = rep.DispatchedAt.UTC().UnixMicro()
	}
	dedupeKey := fmt.Sprintf("dispatch:%s:%s:p%d:%d:%d", rep.ID, category, *rep.PriorityScore, dispatchedStamp, group.ChatID)

	reportID := rep.ID
	chatID := group.ChatID
	groupID := group.ID

	created, _, err := s.outbox.Enqueue(ctx, notification.EnqueueInput{
		ReportID:        &reportID,
		EventType:       notification.EventReportDispatched,
		Channel:         notification.ChannelTelegram,
		RecipientChatID: &chatID,
		TelegramGroupID: &groupID,
		Payload:         payload,
		DedupeKey:       dedupeKey,
		MaxAttempts:     5,
	})
	if err != nil {
		return fmt.Errorf("enqueue report dispatch notification: %w", err)
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "enqueued telegram dispatch notification",
			slog.String("report_id", rep.ID),
			slog.String("ticket_code", payload.TicketCode),
			slog.String("specialization", category),
			slog.Int64("chat_id", group.ChatID),
			slog.Bool("created", created),
		)
	}
	return nil
}

// BuildDispatchPayload constructs the non-PII dispatch notification payload from a Report.
func BuildDispatchPayload(rep report.Report) DispatchPayload {
	ticketCode := strings.TrimSpace(rep.TicketCode)
	if ticketCode == "" && rep.TicketNumber > 0 {
		ticketCode = report.FormatTicketCode(rep.TicketNumber)
	}
	var cat string
	if rep.LocationCategory != nil {
		cat = strings.TrimSpace(*rep.LocationCategory)
	}
	var prio int
	if rep.PriorityScore != nil {
		prio = *rep.PriorityScore
	}
	summary := strings.TrimSpace(rep.Description)
	if rep.DamageSummary != nil && strings.TrimSpace(*rep.DamageSummary) != "" {
		summary = strings.TrimSpace(*rep.DamageSummary)
	}
	var locNote string
	if rep.LocationNote != nil {
		locNote = strings.TrimSpace(*rep.LocationNote)
	}
	mapsURL := strings.TrimSpace(rep.Location.MapsURL)
	if mapsURL == "" {
		mapsURL = report.FormatMapsURL(rep.Latitude, rep.Longitude)
	}
	var respDue *string
	if rep.ResponseDueAt != nil {
		s := rep.ResponseDueAt.UTC().Format(time.RFC3339)
		respDue = &s
	}

	var photoKey, photoMime string
	for _, att := range rep.Attachments {
		if att.Kind == attachment.KindBefore && attachment.IsImageMime(att.MimeType) && strings.TrimSpace(att.StorageKey) != "" {
			photoKey = att.StorageKey
			photoMime = att.MimeType
			break
		}
	}

	return DispatchPayload{
		ReportID:         rep.ID,
		TicketCode:       ticketCode,
		LocationCategory: cat,
		PriorityScore:    prio,
		DamageSummary:    summary,
		Description:      strings.TrimSpace(rep.Description),
		LocationNote:     locNote,
		Latitude:         rep.Latitude,
		Longitude:        rep.Longitude,
		MapsURL:          mapsURL,
		ResponseDueAt:    respDue,
		BeforePhotoKey:   photoKey,
		BeforePhotoMime:  photoMime,
	}
}
