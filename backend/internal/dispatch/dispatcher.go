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

// GroupLookup resolves active Telegram groups configured by specialization or purpose.
type GroupLookup interface {
	GetActiveTelegramGroupForSpecialization(ctx context.Context, specialization string) (technician.TelegramGroup, error)
	GetActiveTelegramGroupByPurpose(ctx context.Context, purpose string) (technician.TelegramGroup, error)
}

// OutboxEnqueuer inserts idempotent Telegram outbox and IN_APP notifications.
type OutboxEnqueuer interface {
	Enqueue(ctx context.Context, in notification.EnqueueInput) (bool, notification.Notification, error)
	EnqueueInApp(ctx context.Context, in notification.EnqueueInput) (bool, notification.Notification, error)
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

// EnqueueAIFailed enqueues a privacy-safe ADMIN_ALERT Telegram notification when AI analysis
// fails and a report enters NEEDS_REVIEW (system-workflow.md §2.8).
func (s *Service) EnqueueAIFailed(ctx context.Context, rep report.Report) error {
	if s == nil || s.groups == nil || s.outbox == nil {
		return nil
	}
	if rep.Status != report.StatusNeedsReview {
		return nil
	}

	group, err := s.groups.GetActiveTelegramGroupByPurpose(ctx, technician.GroupPurposeAdminAlert)
	if err != nil {
		if errors.Is(err, technician.ErrTelegramGroupNotFound) {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "no active ADMIN_ALERT group configured; skipping AI_FAILED alert",
					slog.String("report_id", rep.ID),
				)
			}
			return nil
		}
		return fmt.Errorf("lookup ADMIN_ALERT group for AI_FAILED: %w", err)
	}

	ticketCode := ticketCodeOf(rep)
	var stamp int64
	if rep.NeedsReviewAt != nil {
		stamp = rep.NeedsReviewAt.UTC().UnixMicro()
	}
	dedupeKey := fmt.Sprintf("ai_failed:%s:%d", rep.ID, stamp)
	reportID := rep.ID
	chatID := group.ChatID
	groupID := group.ID

	_, _, err = s.outbox.Enqueue(ctx, notification.EnqueueInput{
		ReportID:        &reportID,
		EventType:       notification.EventAIFailed,
		Channel:         notification.ChannelTelegram,
		RecipientChatID: &chatID,
		TelegramGroupID: &groupID,
		Payload: map[string]any{
			"text": FormatAIFailedAlertMessage(rep),
		},
		DedupeKey:   dedupeKey,
		MaxAttempts: 5,
	})
	if err != nil {
		return fmt.Errorf("enqueue AI_FAILED alert: %w", err)
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "enqueued AI_FAILED telegram alert",
			slog.String("report_id", rep.ID),
			slog.String("ticket_code", ticketCode),
			slog.Int64("chat_id", group.ChatID),
		)
	}
	return nil
}

// EnqueueCriticalReport enqueues a privacy-safe CRITICAL_REPORT Telegram alert when a report
// is classified with priority 5 (Kritis), routing to ESCALATION with fallback to ADMIN_ALERT ([D-18]).
func (s *Service) EnqueueCriticalReport(ctx context.Context, rep report.Report) error {
	if s == nil || s.groups == nil || s.outbox == nil {
		return nil
	}
	if rep.PriorityScore == nil || *rep.PriorityScore != 5 {
		return nil
	}

	fallbackUsed := false
	group, err := s.groups.GetActiveTelegramGroupByPurpose(ctx, technician.GroupPurposeEscalation)
	if err != nil {
		if !errors.Is(err, technician.ErrTelegramGroupNotFound) {
			return fmt.Errorf("lookup ESCALATION group for CRITICAL_REPORT: %w", err)
		}
		fallbackUsed = true
		group, err = s.groups.GetActiveTelegramGroupByPurpose(ctx, technician.GroupPurposeAdminAlert)
		if err != nil {
			if errors.Is(err, technician.ErrTelegramGroupNotFound) {
				if s.logger != nil {
					s.logger.WarnContext(ctx, "neither ESCALATION nor ADMIN_ALERT group configured; skipping CRITICAL_REPORT alert",
						slog.String("report_id", rep.ID),
					)
				}
				return nil
			}
			return fmt.Errorf("lookup ADMIN_ALERT fallback for CRITICAL_REPORT: %w", err)
		}
	}

	reportID := rep.ID
	chatID := group.ChatID
	groupID := group.ID
	dedupeKey := fmt.Sprintf("critical:%s:p5", rep.ID)

	_, _, err = s.outbox.Enqueue(ctx, notification.EnqueueInput{
		ReportID:        &reportID,
		EventType:       notification.EventCriticalReport,
		Channel:         notification.ChannelTelegram,
		RecipientChatID: &chatID,
		TelegramGroupID: &groupID,
		Payload: map[string]any{
			"text": FormatCriticalReportAlertMessage(rep, fallbackUsed),
		},
		DedupeKey:   dedupeKey,
		MaxAttempts: 5,
	})
	if err != nil {
		return fmt.Errorf("enqueue CRITICAL_REPORT alert: %w", err)
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "enqueued CRITICAL_REPORT telegram alert",
			slog.String("report_id", rep.ID),
			slog.String("ticket_code", ticketCodeOf(rep)),
			slog.Int64("chat_id", group.ChatID),
			slog.Bool("fallback_to_admin_alert", fallbackUsed),
		)
	}
	return nil
}

// EnqueueReporterInApp inserts an idempotent IN_APP notification scoped strictly to rep.ReporterID ([D-16]).
func (s *Service) EnqueueReporterInApp(ctx context.Context, rep report.Report, eventType, title, message, dedupeSuffix string) error {
	if s == nil || s.outbox == nil || strings.TrimSpace(rep.ReporterID) == "" {
		return nil
	}
	reportID := rep.ID
	reporterID := rep.ReporterID
	suffix := strings.TrimSpace(dedupeSuffix)
	if suffix == "" {
		suffix = strings.ToLower(strings.TrimSpace(rep.Status))
	}
	dedupeKey := fmt.Sprintf("inapp:%s:%s:%s", rep.ID, strings.TrimSpace(eventType), suffix)

	_, _, err := s.outbox.EnqueueInApp(ctx, notification.EnqueueInput{
		ReportID:        &reportID,
		EventType:       strings.TrimSpace(eventType),
		Channel:         notification.ChannelInApp,
		RecipientUserID: &reporterID,
		Payload: notification.InAppPayload{
			TicketCode:   ticketCodeOf(rep),
			Title:        strings.TrimSpace(title),
			Message:      strings.TrimSpace(message),
			ReportStatus: rep.Status,
		},
		DedupeKey: dedupeKey,
	})
	if err != nil {
		return fmt.Errorf("enqueue reporter IN_APP notification: %w", err)
	}
	return nil
}

var wibZone = time.FixedZone("WIB", 7*3600)

func ticketCodeOf(rep report.Report) string {
	if tc := strings.TrimSpace(rep.TicketCode); tc != "" {
		return tc
	}
	if rep.TicketNumber > 0 {
		return report.FormatTicketCode(rep.TicketNumber)
	}
	return rep.ID
}

func formatWIB(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.In(wibZone).Format("02 Jan 2006 15:04 WIB")
}

func truncateText(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	runes := []rune(trimmed)
	if len(runes) <= maxLen {
		return trimmed
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-3]) + "..."
}

// FormatAIFailedAlertMessage builds a PII-free ADMIN_ALERT message for AI_FAILED (NEEDS_REVIEW).
func FormatAIFailedAlertMessage(rep report.Report) string {
	loc := "-"
	if rep.LocationNote != nil && strings.TrimSpace(*rep.LocationNote) != "" {
		loc = truncateText(*rep.LocationNote, 180)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[PERLU TINJAUAN MANUAL - AI GAGAL] %s\n", ticketCodeOf(rep))
	fmt.Fprintf(&b, "Status        : Perlu Tinjauan Admin (NEEDS_REVIEW)\n")
	fmt.Fprintf(&b, "Deskripsi     : %s\n", truncateText(rep.Description, 240))
	fmt.Fprintf(&b, "Lokasi        : %s\n", loc)
	if rep.ReviewDueAt != nil {
		fmt.Fprintf(&b, "Batas tinjauan: %s\n", formatWIB(rep.ReviewDueAt))
	}
	fmt.Fprintf(&b, "Tindakan      : Mohon Admin menetapkan kategori dan prioritas secara manual di Dashboard Admin.")
	return b.String()
}

// FormatCriticalReportAlertMessage builds a PII-free ESCALATION / ADMIN_ALERT message for P5 CRITICAL_REPORT.
func FormatCriticalReportAlertMessage(rep report.Report, fallbackToAdmin bool) string {
	cat := "-"
	if rep.LocationCategory != nil {
		switch strings.TrimSpace(*rep.LocationCategory) {
		case report.CategoryClassroom:
			cat = "Ruang Kelas"
		case report.CategoryPublicInfrastructure:
			cat = "Infrastruktur Umum"
		}
	}
	summary := rep.Description
	if rep.DamageSummary != nil && strings.TrimSpace(*rep.DamageSummary) != "" {
		summary = *rep.DamageSummary
	}
	loc := "-"
	if rep.LocationNote != nil && strings.TrimSpace(*rep.LocationNote) != "" {
		loc = truncateText(*rep.LocationNote, 180)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[LAPORAN KRITIS P5] %s\n", ticketCodeOf(rep))
	fmt.Fprintf(&b, "Prioritas     : 5 - Kritis\n")
	fmt.Fprintf(&b, "Kategori      : %s\n", cat)
	fmt.Fprintf(&b, "Ringkasan     : %s\n", truncateText(summary, 240))
	fmt.Fprintf(&b, "Lokasi        : %s\n", loc)
	if rep.ResponseDueAt != nil {
		fmt.Fprintf(&b, "Batas respons : %s\n", formatWIB(rep.ResponseDueAt))
	}
	if fallbackToAdmin {
		fmt.Fprintf(&b, "Catatan       : Dikirim ke grup ADMIN_ALERT (grup ESCALATION belum terdaftar).\n")
	}
	fmt.Fprintf(&b, "Tindakan      : Laporan prioritas kritis terdeteksi. Mohon pemantauan respons segera.")
	return b.String()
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
