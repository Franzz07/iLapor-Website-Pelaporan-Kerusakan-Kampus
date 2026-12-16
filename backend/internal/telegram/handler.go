package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/dispatch"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/storage"
	"ilapor/backend/internal/technician"
)

// TechnicianService defines the technician operations required by the Telegram bot handler.
type TechnicianService interface {
	RedeemLinkCode(ctx context.Context, rawCode string, telegramUserID int64, telegramUsername string, privateChatID int64) (technician.Technician, error)
	GetByTelegramUserID(ctx context.Context, telegramUserID int64) (technician.Technician, error)
	SetPendingAfterReport(ctx context.Context, technicianID string, reportID *string) error
	GetTelegramGroupByChatID(ctx context.Context, chatID int64) (technician.TelegramGroup, error)
}

// ReportService defines the report operations required by the Telegram bot handler.
type ReportService interface {
	Claim(ctx context.Context, reportID string, technicianID string, via string) (report.Report, error)
	StartWorkByTechnician(ctx context.Context, technicianID string, reportID string) (report.Report, error)
	CompleteByTechnician(ctx context.Context, technicianID string, reportID string) (report.Report, error)
	GetForTechnician(ctx context.Context, technicianID string, specialization string, reportID string) (report.Report, error)
	ListActiveForTechnician(ctx context.Context, technicianID string) ([]report.Report, error)
}

// AttachmentService defines the AFTER photo upload operation required by the Telegram bot handler.
type AttachmentService interface {
	UploadAfterByTechnician(ctx context.Context, technicianID string, telegramFileID string, in attachment.UploadInput) (attachment.Attachment, error)
}

// SentMessageLookup finds previously delivered Telegram group notifications for a report
// so group messages can be synchronized when status changes happen via DM.
type SentMessageLookup interface {
	ListSentTelegramByReport(ctx context.Context, reportID string) ([]notification.Notification, error)
}

// OutboxSender implements notification.Sender to deliver TELEGRAM outbox entries via BotAPI.
type OutboxSender struct {
	bot           BotAPI
	fileStor      storage.Storage
	maxPhotoBytes int64
	logger        *slog.Logger
}

// NewOutboxSender constructs a Telegram outbox notification sender.
func NewOutboxSender(bot BotAPI, fileStor storage.Storage, maxPhotoBytes int64, logger *slog.Logger) *OutboxSender {
	if maxPhotoBytes <= 0 {
		maxPhotoBytes = attachment.DefaultImageMaxBytes
	}
	return &OutboxSender{
		bot:           bot,
		fileStor:      fileStor,
		maxPhotoBytes: maxPhotoBytes,
		logger:        logger,
	}
}

// Send delivers a single TELEGRAM outbox row. Failures return retry metadata without touching reports.status.
func (s *OutboxSender) Send(ctx context.Context, n notification.Notification) (int64, time.Duration, bool, error) {
	if n.RecipientChatID == nil || *n.RecipientChatID == 0 {
		return 0, 0, true, errors.New("missing recipient_chat_id on telegram notification")
	}
	chatID := *n.RecipientChatID

	switch n.EventType {
	case notification.EventReportDispatched:
		var payload dispatch.DispatchPayload
		if err := json.Unmarshal(n.Payload, &payload); err != nil {
			return 0, 0, true, fmt.Errorf("decode dispatch payload: %w", err)
		}
		text := FormatGroupDispatchMessage(payload, "")
		markup := GroupDispatchKeyboard(payload.ReportID, payload.MapsURL, true)

		if payload.BeforePhotoKey != "" && s.fileStor != nil {
			photoBytes, readErr := s.readLocalPhoto(ctx, payload.BeforePhotoKey)
			if readErr == nil && len(photoBytes) > 0 {
				msg, err := s.bot.SendPhoto(ctx, SendPhotoRequest{
					ChatID:      chatID,
					Caption:     text,
					Filename:    "before" + extForMime(payload.BeforePhotoMime),
					MimeType:    payload.BeforePhotoMime,
					PhotoData:   photoBytes,
					ReplyMarkup: markup,
				})
				if err == nil {
					return msg.MessageID, 0, false, nil
				}
				// On the final attempt, if uploading a large photo still times out, fall back to text+buttons
				// so the technician group still receives the report notification.
				if errors.Is(err, context.DeadlineExceeded) && n.MaxAttempts > 0 && n.Attempts >= n.MaxAttempts {
					if s.logger != nil {
						s.logger.WarnContext(ctx, "telegram sendPhoto timed out on final attempt; falling back to text dispatch",
							slog.String("report_id", payload.ReportID),
							slog.Int("attempts", n.Attempts),
						)
					}
					fbCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					fbMsg, fbErr := s.bot.SendMessage(fbCtx, SendMessageRequest{
						ChatID:                chatID,
						Text:                  text,
						DisableWebPagePreview: true,
						ReplyMarkup:           markup,
					})
					cancel()
					if fbErr == nil {
						return fbMsg.MessageID, 0, false, nil
					}
					return 0, extractRetryAfter(fbErr), isPermanentAPIError(fbErr), fbErr
				}
				return 0, extractRetryAfter(err), isPermanentAPIError(err), err
			}
			if readErr != nil && s.logger != nil {
				s.logger.WarnContext(ctx, "before photo unavailable for telegram dispatch; falling back to text message",
					slog.String("report_id", payload.ReportID),
					slog.String("error", readErr.Error()),
				)
			}
		}

		msg, err := s.bot.SendMessage(ctx, SendMessageRequest{
			ChatID:                chatID,
			Text:                  text,
			DisableWebPagePreview: true,
			ReplyMarkup:           markup,
		})
		if err != nil {
			return 0, extractRetryAfter(err), isPermanentAPIError(err), err
		}
		return msg.MessageID, 0, false, nil

	default:
		var generic struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(n.Payload, &generic)
		if strings.TrimSpace(generic.Text) == "" {
			return 0, 0, true, fmt.Errorf("unsupported notification event_type %q", n.EventType)
		}
		msg, err := s.bot.SendMessage(ctx, SendMessageRequest{
			ChatID:                chatID,
			Text:                  generic.Text,
			DisableWebPagePreview: true,
		})
		if err != nil {
			return 0, extractRetryAfter(err), isPermanentAPIError(err), err
		}
		return msg.MessageID, 0, false, nil
	}
}

func (s *OutboxSender) readLocalPhoto(ctx context.Context, storageKey string) ([]byte, error) {
	rc, err := s.fileStor.Open(ctx, storageKey)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, s.maxPhotoBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.maxPhotoBytes {
		return nil, attachment.ErrImageTooLarge
	}
	return data, nil
}

func extForMime(mimeType string) string {
	switch mimeType {
	case attachment.MimePNG:
		return ".png"
	case attachment.MimeWebP:
		return ".webp"
	default:
		return ".jpg"
	}
}

func extractRetryAfter(err error) time.Duration {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return apiErr.RetryAfter
	}
	return 0
}

func isPermanentAPIError(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return apiErr.Permanent
	}
	return false
}

// Handler routes incoming Telegram updates (commands, inline callbacks, and AFTER photo uploads)
// through the existing technician, report, and attachment domain services.
type Handler struct {
	bot             BotAPI
	techSvc         TechnicianService
	reportSvc       ReportService
	attSvc          AttachmentService
	sentLookup      SentMessageLookup
	fileStor        storage.Storage
	maxPhotoBytes   int64
	groupInviteURLs map[string]string
	logger          *slog.Logger
}

// NewHandler constructs a Telegram update handler.
func NewHandler(
	bot BotAPI,
	techSvc TechnicianService,
	reportSvc ReportService,
	attSvc AttachmentService,
	sentLookup SentMessageLookup,
	fileStor storage.Storage,
	maxPhotoBytes int64,
	logger *slog.Logger,
) *Handler {
	if maxPhotoBytes <= 0 {
		maxPhotoBytes = attachment.DefaultImageMaxBytes
	}
	return &Handler{
		bot:             bot,
		techSvc:         techSvc,
		reportSvc:       reportSvc,
		attSvc:          attSvc,
		sentLookup:      sentLookup,
		fileStor:        fileStor,
		maxPhotoBytes:   maxPhotoBytes,
		groupInviteURLs: make(map[string]string),
		logger:          logger,
	}
}

// WithGroupInviteURLs configures per-specialization Telegram group invite links sent to
// technicians upon successful /start activation.
func (h *Handler) WithGroupInviteURLs(classroomURL, infraURL string) *Handler {
	if h.groupInviteURLs == nil {
		h.groupInviteURLs = make(map[string]string)
	}
	if u := strings.TrimSpace(classroomURL); u != "" {
		h.groupInviteURLs[technician.SpecializationClassroom] = u
	} else {
		delete(h.groupInviteURLs, technician.SpecializationClassroom)
	}
	if u := strings.TrimSpace(infraURL); u != "" {
		h.groupInviteURLs[technician.SpecializationPublicInfrastructure] = u
	} else {
		delete(h.groupInviteURLs, technician.SpecializationPublicInfrastructure)
	}
	return h
}

func (h *Handler) groupInviteURL(specialization string) string {
	if h == nil || h.groupInviteURLs == nil {
		return ""
	}
	return strings.TrimSpace(h.groupInviteURLs[strings.TrimSpace(specialization)])
}

// HandleUpdate dispatches one Telegram Update safely.
func (h *Handler) HandleUpdate(ctx context.Context, upd Update) {
	if upd.CallbackQuery != nil {
		h.handleCallbackQuery(ctx, upd.CallbackQuery)
		return
	}
	if upd.Message != nil {
		h.handleMessage(ctx, upd.Message)
	}
}

func (h *Handler) handleMessage(ctx context.Context, msg *Message) {
	if msg == nil {
		return
	}
	text := strings.TrimSpace(msg.Text)
	if strings.HasPrefix(text, "/") {
		cmd, arg := parseCommand(text)
		switch cmd {
		case "/start":
			h.handleStartCommand(ctx, msg, arg)
		case "/tugas":
			h.handleTasksCommand(ctx, msg)
		case "/chatid":
			h.handleChatIDCommand(ctx, msg)
		}
		return
	}

	// Only accept AFTER evidence uploads in private technician DM.
	if msg.Chat.Type == "private" && (len(msg.Photo) > 0 || msg.Document != nil || msg.Video != nil) {
		h.handleIncomingAfterMedia(ctx, msg)
	}
}

func parseCommand(text string) (cmd string, arg string) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 {
		return "", ""
	}
	rawCmd := fields[0]
	if at := strings.IndexByte(rawCmd, '@'); at > 0 {
		rawCmd = rawCmd[:at]
	}
	cmd = strings.ToLower(rawCmd)
	if len(fields) > 1 {
		arg = strings.TrimSpace(strings.Join(fields[1:], " "))
	}
	return cmd, arg
}

func (h *Handler) handleStartCommand(ctx context.Context, msg *Message, code string) {
	if msg.Chat.Type != "private" {
		if code != "" {
			h.replyText(ctx, msg.Chat.ID, msg.MessageID,
				"Demi keamanan, kirim perintah /start KODE_AKTIVASI melalui chat pribadi (DM) ke bot ini, bukan di grup.")
		}
		return
	}
	if msg.From == nil {
		return
	}

	if code == "" {
		existing, err := h.techSvc.GetByTelegramUserID(ctx, msg.From.ID)
		if err == nil && existing.IsActive && existing.OnboardingStatus == technician.OnboardingActive {
			h.sendActivationReply(ctx, msg.Chat.ID, existing, false)
			return
		}
		h.replyText(ctx, msg.Chat.ID, 0,
			"Selamat datang di Bot Teknisi iLapor Tel-U.\n\nUntuk menghubungkan akun Telegram Anda, minta kode aktivasi satu kali dari Admin lalu kirim:\n/start KODE_AKTIVASI")
		return
	}

	linked, err := h.techSvc.RedeemLinkCode(ctx, code, msg.From.ID, msg.From.Username, msg.Chat.ID)
	if err != nil {
		switch {
		case errors.Is(err, technician.ErrInvalidLinkCode):
			h.replyText(ctx, msg.Chat.ID, 0,
				"Kode aktivasi tidak valid, sudah dipakai, atau telah kedaluwarsa. Minta kode aktivasi baru kepada Admin.")
		case errors.Is(err, technician.ErrTelegramAlreadyLinked):
			h.replyText(ctx, msg.Chat.ID, 0,
				"Akun Telegram ini sudah terhubung dengan profil teknisi lain. Hubungi Admin bila perlu perubahan.")
		default:
			if h.logger != nil {
				h.logger.ErrorContext(ctx, "redeem telegram link code failed", slog.String("error", err.Error()))
			}
			h.replyText(ctx, msg.Chat.ID, 0, "Gagal memproses kode aktivasi saat ini. Silakan coba lagi sebentar.")
		}
		return
	}

	h.sendActivationReply(ctx, msg.Chat.ID, linked, true)
}

func (h *Handler) sendActivationReply(ctx context.Context, chatID int64, tech technician.Technician, justActivated bool) {
	specLabel := CategoryLabel(tech.Specialization)
	inviteURL := h.groupInviteURL(tech.Specialization)

	var text string
	if justActivated {
		if inviteURL != "" {
			text = fmt.Sprintf(
				"Aktivasi berhasil.\nNama: %s\nSpesialisasi: %s\nStatus: AKTIF\n\nSilakan bergabung ke grup teknisi %s untuk menerima notifikasi laporan baru:\n%s\n\nGunakan /tugas untuk melihat tugas aktif Anda.",
				tech.FullName, specLabel, specLabel, inviteURL,
			)
		} else {
			text = fmt.Sprintf(
				"Aktivasi berhasil.\nNama: %s\nSpesialisasi: %s\nStatus: AKTIF\n\nAnda akan menerima notifikasi laporan baru di grup spesialisasi Anda. Gunakan /tugas untuk melihat tugas aktif Anda.",
				tech.FullName, specLabel,
			)
		}
	} else {
		if inviteURL != "" {
			text = fmt.Sprintf(
				"Halo %s.\nAkun teknisi Anda sudah aktif.\nSpesialisasi: %s\n\nLink grup teknisi %s:\n%s\n\nKetik /tugas untuk melihat daftar tugas yang sedang Anda tangani.",
				tech.FullName, specLabel, specLabel, inviteURL,
			)
		} else {
			text = fmt.Sprintf(
				"Halo %s.\nAkun teknisi Anda sudah aktif.\nSpesialisasi: %s\n\nKetik /tugas untuk melihat daftar tugas yang sedang Anda tangani.",
				tech.FullName, specLabel,
			)
		}
	}

	var markup *InlineKeyboardMarkup
	if inviteURL != "" {
		markup = &InlineKeyboardMarkup{
			InlineKeyboard: [][]InlineKeyboardButton{
				{
					{
						Text: fmt.Sprintf("Gabung Grup Teknisi %s", specLabel),
						URL:  inviteURL,
					},
				},
			},
		}
	}

	_, err := h.bot.SendMessage(ctx, SendMessageRequest{
		ChatID:                chatID,
		Text:                  text,
		DisableWebPagePreview: true,
		ReplyMarkup:           markup,
	})
	if err != nil && h.logger != nil {
		h.logger.WarnContext(ctx, "failed to send telegram activation reply", slog.String("error", err.Error()))
	}
}

func (h *Handler) handleTasksCommand(ctx context.Context, msg *Message) {
	if msg.Chat.Type != "private" || msg.From == nil {
		return
	}
	tech, err := h.requireActiveTechnician(ctx, msg.From.ID)
	if err != nil {
		h.replyText(ctx, msg.Chat.ID, 0, "Akun Telegram Anda belum terdaftar atau belum aktif sebagai teknisi. Hubungi Admin untuk mendapatkan kode aktivasi.")
		return
	}

	tasks, err := h.reportSvc.ListActiveForTechnician(ctx, tech.ID)
	if err != nil {
		if h.logger != nil {
			h.logger.ErrorContext(ctx, "list active tasks for technician failed", slog.String("error", err.Error()))
		}
		h.replyText(ctx, msg.Chat.ID, 0, "Gagal mengambil daftar tugas aktif. Silakan coba lagi.")
		return
	}
	if len(tasks) == 0 {
		h.replyText(ctx, msg.Chat.ID, 0, "Belum ada tugas aktif yang sedang Anda tangani saat ini.")
		return
	}

	for _, rep := range tasks {
		_, _ = h.bot.SendMessage(ctx, SendMessageRequest{
			ChatID:                msg.Chat.ID,
			Text:                  FormatReportDetailDM(rep),
			DisableWebPagePreview: true,
			ReplyMarkup:           TechnicianTaskKeyboard(rep),
		})
	}
}

// handleChatIDCommand strictly enforces that only authorized group administrators (creator/administrator
// or anonymous group admin) may run /chatid in a Telegram group/supergroup to register or update group config.
func (h *Handler) handleChatIDCommand(ctx context.Context, msg *Message) {
	if msg.Chat.Type != "group" && msg.Chat.Type != "supergroup" {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			"Perintah /chatid hanya dapat digunakan di dalam grup Telegram oleh admin grup yang berwenang.")
		return
	}

	authorized := false
	if msg.SenderChat != nil && msg.SenderChat.ID == msg.Chat.ID {
		// Telegram anonymous group administrator posting as the group itself.
		authorized = true
	} else if msg.From != nil && !msg.From.IsBot {
		member, err := h.bot.GetChatMember(ctx, msg.Chat.ID, msg.From.ID)
		if err == nil && (member.Status == "creator" || member.Status == "administrator") {
			authorized = true
		} else if err != nil && h.logger != nil {
			h.logger.WarnContext(ctx, "getChatMember check failed for /chatid",
				slog.Int64("chat_id", msg.Chat.ID),
				slog.String("error", err.Error()),
			)
		}
	}

	if !authorized {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			"Akses ditolak. Perintah /chatid hanya boleh digunakan oleh admin grup yang berwenang untuk mendaftarkan atau memperbarui konfigurasi grup.")
		return
	}

	statusLine := "Status: Belum terdaftar di Dashboard Admin."
	if grp, err := h.techSvc.GetTelegramGroupByChatID(ctx, msg.Chat.ID); err == nil {
		specText := grp.Purpose
		if grp.Specialization != nil && *grp.Specialization != "" {
			specText = fmt.Sprintf("%s (%s)", grp.Purpose, CategoryLabel(*grp.Specialization))
		}
		activeLabel := "Nonaktif"
		if grp.IsActive {
			activeLabel = "Aktif"
		}
		statusLine = fmt.Sprintf("Status: Terdaftar sebagai %s [%s].", specText, activeLabel)
	}

	title := strings.TrimSpace(msg.Chat.Title)
	if title == "" {
		title = "Grup Telegram"
	}
	h.replyText(ctx, msg.Chat.ID, msg.MessageID, fmt.Sprintf(
		"Konfigurasi Grup Telegram\nNama Grup : %s\nChat ID   : %d\n%s\n\nGunakan Chat ID ini di Dashboard Web Admin (/admin) untuk mendaftarkan atau memperbarui grup.",
		title, msg.Chat.ID, statusLine,
	))
}

func (h *Handler) handleCallbackQuery(ctx context.Context, cb *CallbackQuery) {
	if cb == nil {
		return
	}
	answered := false
	answer := func(text string, showAlert bool) {
		if answered {
			return
		}
		answered = true
		_ = h.bot.AnswerCallbackQuery(ctx, cb.ID, text, showAlert)
	}
	defer func() {
		// Guarantee the Telegram client button never stays stuck in a loading state.
		if !answered {
			_ = h.bot.AnswerCallbackQuery(ctx, cb.ID, "", false)
		}
	}()

	action, reportID, ok := ParseCallbackData(cb.Data)
	if !ok {
		answer("Aksi tombol tidak valid.", true)
		return
	}

	tech, err := h.requireActiveTechnician(ctx, cb.From.ID)
	if err != nil {
		answer("Akun Telegram Anda belum terdaftar atau belum aktif sebagai teknisi. Hubungi Admin.", true)
		return
	}

	switch action {
	case ActionClaim:
		h.handleClaimCallback(ctx, cb, tech, reportID, answer)
	case ActionDetail:
		h.handleDetailCallback(ctx, cb, tech, reportID, answer)
	case ActionStartWork:
		h.handleStartWorkCallback(ctx, cb, tech, reportID, answer)
	case ActionAfterPhoto:
		h.handleRequestAfterPhotoCallback(ctx, cb, tech, reportID, answer)
	case ActionComplete:
		h.handleCompleteCallback(ctx, cb, tech, reportID, answer)
	default:
		answer("Aksi tidak dikenali.", true)
	}
}

func (h *Handler) handleClaimCallback(
	ctx context.Context,
	cb *CallbackQuery,
	tech technician.Technician,
	reportID string,
	answer func(string, bool),
) {
	rep, err := h.reportSvc.Claim(ctx, reportID, tech.ID, report.ViaTelegram)
	if err != nil {
		switch {
		case errors.Is(err, report.ErrAlreadyClaimed):
			answer("Tugas ini sudah diambil oleh teknisi lain.", true)
		case errors.Is(err, report.ErrSpecializationMismatch):
			answer("Tugas ini bukan untuk spesialisasi Anda.", true)
		case errors.Is(err, report.ErrTechnicianNotActive):
			answer("Akun teknisi Anda sedang tidak aktif.", true)
		case errors.Is(err, report.ErrInvalidTransition):
			answer("Laporan tidak lagi berada pada status tersedia untuk diklaim.", true)
		default:
			if h.logger != nil {
				h.logger.ErrorContext(ctx, "telegram claim failed",
					slog.String("report_id", reportID),
					slog.String("technician_id", tech.ID),
					slog.String("error", err.Error()),
				)
			}
			answer("Gagal mengambil tugas. Silakan coba lagi.", true)
		}
		return
	}

	answer("Tugas berhasil diambil! Kontrol pengerjaan dikirim ke chat pribadi (DM) bot.", false)

	statusNote := fmt.Sprintf("Diambil oleh %s (ASSIGNED)", tech.FullName)
	h.syncGroupMessage(ctx, cb.Message, rep, statusNote, false)

	dmChatID := h.privateChatID(tech, cb.From.ID)
	_, err = h.bot.SendMessage(ctx, SendMessageRequest{
		ChatID:                dmChatID,
		Text:                  "Tugas berhasil Anda ambil.\n\n" + FormatReportDetailDM(rep),
		DisableWebPagePreview: true,
		ReplyMarkup:           TechnicianTaskKeyboard(rep),
	})
	if err != nil && h.logger != nil {
		h.logger.WarnContext(ctx, "failed to send DM task card after claim",
			slog.String("report_id", reportID),
			slog.String("technician_id", tech.ID),
			slog.String("error", err.Error()),
		)
	}
}

func (h *Handler) handleDetailCallback(
	ctx context.Context,
	cb *CallbackQuery,
	tech technician.Technician,
	reportID string,
	answer func(string, bool),
) {
	rep, err := h.reportSvc.GetForTechnician(ctx, tech.ID, tech.Specialization, reportID)
	if err != nil {
		if errors.Is(err, report.ErrForbiddenReportAccess) || errors.Is(err, report.ErrReportNotFound) {
			answer("Anda tidak memiliki akses untuk melihat detail laporan ini.", true)
			return
		}
		answer("Gagal memuat detail laporan.", true)
		return
	}

	dmChatID := h.privateChatID(tech, cb.From.ID)
	var markup *InlineKeyboardMarkup
	if rep.AssignedTechnicianID != nil && *rep.AssignedTechnicianID == tech.ID {
		markup = TechnicianTaskKeyboard(rep)
	} else {
		markup = GroupDispatchKeyboard(rep.ID, rep.Location.MapsURL, rep.Status == report.StatusDispatched)
	}

	_, sendErr := h.bot.SendMessage(ctx, SendMessageRequest{
		ChatID:                dmChatID,
		Text:                  FormatReportDetailDM(rep),
		DisableWebPagePreview: true,
		ReplyMarkup:           markup,
	})
	if sendErr != nil {
		answer("Gagal mengirim detail ke DM. Pastikan Anda sudah membuka chat pribadi dengan bot.", true)
		return
	}

	if cb.Message != nil && cb.Message.Chat.Type != "private" {
		answer("Detail laporan dikirim ke chat pribadi (DM) Anda.", false)
	} else {
		answer("Detail laporan ditampilkan.", false)
	}
}

func (h *Handler) handleStartWorkCallback(
	ctx context.Context,
	cb *CallbackQuery,
	tech technician.Technician,
	reportID string,
	answer func(string, bool),
) {
	rep, err := h.reportSvc.StartWorkByTechnician(ctx, tech.ID, reportID)
	if err != nil {
		switch {
		case errors.Is(err, report.ErrForbiddenReportAccess):
			answer("Hanya teknisi yang ditugaskan yang dapat memulai pekerjaan ini.", true)
		case errors.Is(err, report.ErrInvalidTransition):
			answer("Status laporan tidak dapat dimulai (mungkin sudah sedang dikerjakan atau selesai).", true)
		case errors.Is(err, report.ErrTechnicianNotActive):
			answer("Akun teknisi Anda tidak aktif.", true)
		default:
			answer("Gagal memperbarui status pengerjaan.", true)
		}
		return
	}

	answer("Status diperbarui: Sedang Dikerjakan.", false)
	if cb.Message != nil && cb.Message.Chat.Type == "private" {
		_ = h.bot.EditMessageText(ctx, EditMessageTextRequest{
			ChatID:                cb.Message.Chat.ID,
			MessageID:             cb.Message.MessageID,
			Text:                  FormatReportDetailDM(rep),
			DisableWebPagePreview: true,
			ReplyMarkup:           TechnicianTaskKeyboard(rep),
		})
	}
	h.syncTrackedGroupMessages(ctx, rep, fmt.Sprintf("Sedang dikerjakan oleh %s (IN_PROGRESS)", tech.FullName))
}

func (h *Handler) handleRequestAfterPhotoCallback(
	ctx context.Context,
	cb *CallbackQuery,
	tech technician.Technician,
	reportID string,
	answer func(string, bool),
) {
	rep, err := h.reportSvc.GetForTechnician(ctx, tech.ID, tech.Specialization, reportID)
	if err != nil || rep.AssignedTechnicianID == nil || *rep.AssignedTechnicianID != tech.ID {
		answer("Hanya teknisi yang ditugaskan yang dapat mengunggah foto AFTER.", true)
		return
	}
	if rep.Status != report.StatusInProgress && rep.Status != report.StatusAssigned {
		answer("Laporan tidak berada pada status pengerjaan aktif.", true)
		return
	}

	if err := h.techSvc.SetPendingAfterReport(ctx, tech.ID, &rep.ID); err != nil {
		answer("Gagal menyiapkan sesi unggah foto AFTER. Silakan coba lagi.", true)
		return
	}

	answer("Silakan kirim foto AFTER di chat pribadi ini.", false)
	dmChatID := h.privateChatID(tech, cb.From.ID)
	h.replyText(ctx, dmChatID, 0, fmt.Sprintf(
		"Silakan kirim foto bukti penyelesaian (AFTER) untuk tiket %s langsung di chat ini.\nKetentuan: format foto JPEG/PNG/WebP, ukuran maksimal %d MB (video tidak diterima).",
		rep.TicketCode, h.maxPhotoBytes/(1024*1024),
	))
}

func (h *Handler) handleCompleteCallback(
	ctx context.Context,
	cb *CallbackQuery,
	tech technician.Technician,
	reportID string,
	answer func(string, bool),
) {
	rep, err := h.reportSvc.CompleteByTechnician(ctx, tech.ID, reportID)
	if err != nil {
		switch {
		case errors.Is(err, report.ErrAfterPhotoRequired):
			answer("Wajib unggah minimal 1 foto AFTER yang berhasil tersimpan sebelum menyelesaikan tugas.", true)
		case errors.Is(err, report.ErrForbiddenReportAccess):
			answer("Hanya teknisi yang ditugaskan yang dapat menyelesaikan tugas ini.", true)
		case errors.Is(err, report.ErrInvalidTransition):
			answer("Tugas harus berstatus Sedang Dikerjakan sebelum dapat diselesaikan.", true)
		case errors.Is(err, report.ErrTechnicianNotActive):
			answer("Akun teknisi Anda tidak aktif.", true)
		default:
			answer("Gagal menyelesaikan tugas. Silakan coba lagi.", true)
		}
		return
	}

	// Clear any pending AFTER upload pointer once task is completed.
	_ = h.techSvc.SetPendingAfterReport(ctx, tech.ID, nil)

	answer("Tugas selesai! Status laporan telah diperbarui menjadi COMPLETED.", false)
	if cb.Message != nil && cb.Message.Chat.Type == "private" {
		_ = h.bot.EditMessageText(ctx, EditMessageTextRequest{
			ChatID:                cb.Message.Chat.ID,
			MessageID:             cb.Message.MessageID,
			Text:                  "Tugas Selesai.\n\n" + FormatReportDetailDM(rep),
			DisableWebPagePreview: true,
			ReplyMarkup:           TechnicianTaskKeyboard(rep),
		})
	}
	h.syncTrackedGroupMessages(ctx, rep, fmt.Sprintf("Selesai oleh %s (COMPLETED)", tech.FullName))
}

// handleIncomingAfterMedia validates, downloads, and durably stores an AFTER photo sent via DM.
// Only after attachment.Service.UploadAfterByTechnician commits both file and DB row does the bot
// clear pending_after_report_id and send a confirmation message with the Selesai button.
func (h *Handler) handleIncomingAfterMedia(ctx context.Context, msg *Message) {
	if msg.From == nil {
		return
	}
	tech, err := h.requireActiveTechnician(ctx, msg.From.ID)
	if err != nil {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			"Akun Telegram Anda belum terdaftar atau belum aktif sebagai teknisi.")
		return
	}
	if tech.PendingAfterReportID == nil || strings.TrimSpace(*tech.PendingAfterReportID) == "" {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			"Pilih tombol 'Kirim Foto After' pada kartu tugas Anda terlebih dahulu (ketik /tugas untuk melihat tugas aktif).")
		return
	}
	reportID := strings.TrimSpace(*tech.PendingAfterReportID)

	if msg.Video != nil && len(msg.Photo) == 0 && msg.Document == nil {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			"Bukti penyelesaian (AFTER) wajib berupa foto (JPEG/PNG/WebP), bukan video. Silakan kirim ulang sebagai foto.")
		return
	}

	fileID, origFilename, declaredSize := selectAfterFile(msg, h.maxPhotoBytes)
	if fileID == "" {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			fmt.Sprintf("Foto terlalu besar (maksimal %d MB) atau tidak valid. Silakan kirim ulang foto dengan ukuran lebih kecil.", h.maxPhotoBytes/(1024*1024)))
		return
	}

	fileInfo, err := h.bot.GetFile(ctx, fileID)
	if err != nil {
		if h.logger != nil {
			h.logger.WarnContext(ctx, "telegram getFile failed for AFTER photo", slog.String("error", err.Error()))
		}
		h.replyText(ctx, msg.Chat.ID, msg.MessageID, "Gagal mengambil informasi file foto dari Telegram. Silakan kirim ulang foto.")
		return
	}
	if fileInfo.FileSize > h.maxPhotoBytes {
		h.replyText(ctx, msg.Chat.ID, msg.MessageID,
			fmt.Sprintf("Ukuran foto melebihi batas maksimal %d MB. Foto belum disimpan, silakan kirim ulang foto yang lebih kecil.", h.maxPhotoBytes/(1024*1024)))
		return
	}
	if fileInfo.FileSize > 0 {
		declaredSize = fileInfo.FileSize
	}

	rc, err := h.bot.DownloadFile(ctx, fileInfo.FilePath, h.maxPhotoBytes)
	if err != nil {
		if h.logger != nil {
			h.logger.WarnContext(ctx, "telegram downloadFile failed for AFTER photo", slog.String("error", err.Error()))
		}
		h.replyText(ctx, msg.Chat.ID, msg.MessageID, "Gagal mengunduh foto dari Telegram. Foto belum disimpan, silakan kirim ulang.")
		return
	}
	defer rc.Close()

	savedAtt, err := h.attSvc.UploadAfterByTechnician(ctx, tech.ID, fileID, attachment.UploadInput{
		ReportID:         reportID,
		OriginalFilename: origFilename,
		Reader:           rc,
		DeclaredSize:     declaredSize,
	})
	if err != nil {
		switch {
		case errors.Is(err, attachment.ErrUnsupportedFileType), errors.Is(err, attachment.ErrVideoNotAllowed):
			h.replyText(ctx, msg.Chat.ID, msg.MessageID,
				"Format file tidak didukung. Bukti AFTER hanya menerima foto JPEG, PNG, atau WebP. Foto belum disimpan, silakan kirim ulang.")
		case errors.Is(err, attachment.ErrFileTooLarge), errors.Is(err, attachment.ErrImageTooLarge):
			h.replyText(ctx, msg.Chat.ID, msg.MessageID,
				fmt.Sprintf("Ukuran foto melebihi batas maksimal %d MB. Foto belum disimpan, silakan kirim ulang.", h.maxPhotoBytes/(1024*1024)))
		case errors.Is(err, attachment.ErrTooManyAttachments):
			_ = h.techSvc.SetPendingAfterReport(ctx, tech.ID, nil)
			h.replyText(ctx, msg.Chat.ID, msg.MessageID,
				"Jumlah maksimal foto AFTER untuk laporan ini sudah tercapai. Anda dapat langsung menekan tombol Selesai.")
		case errors.Is(err, attachment.ErrForbiddenReportAccess), errors.Is(err, attachment.ErrReportNotFound):
			_ = h.techSvc.SetPendingAfterReport(ctx, tech.ID, nil)
			h.replyText(ctx, msg.Chat.ID, msg.MessageID,
				"Anda tidak lagi ditugaskan pada laporan tersebut atau status laporan sudah berubah. Sesi unggah foto dibatalkan.")
		default:
			if h.logger != nil {
				h.logger.ErrorContext(ctx, "save AFTER photo from telegram failed",
					slog.String("report_id", reportID),
					slog.String("technician_id", tech.ID),
					slog.String("error", err.Error()),
				)
			}
			h.replyText(ctx, msg.Chat.ID, msg.MessageID,
				"Gagal menyimpan foto AFTER ke server. Silakan kirim ulang foto.")
		}
		return
	}

	// Only clear pending state AFTER durable disk + DB persistence succeeded.
	_ = h.techSvc.SetPendingAfterReport(ctx, tech.ID, nil)

	ticketLabel := reportID
	afterCount := 1
	var completeMarkup *InlineKeyboardMarkup
	if rep, getErr := h.reportSvc.GetForTechnician(ctx, tech.ID, tech.Specialization, reportID); getErr == nil {
		ticketLabel = rep.TicketCode
		count := 0
		for _, a := range rep.Attachments {
			if a.Kind == attachment.KindAfter {
				count++
			}
		}
		if count > 0 {
			afterCount = count
		}
		completeMarkup = &InlineKeyboardMarkup{
			InlineKeyboard: [][]InlineKeyboardButton{
				{
					{Text: "Selesai", CallbackData: FormatCallbackData(ActionComplete, rep.ID)},
					{Text: "Tambah Foto After", CallbackData: FormatCallbackData(ActionAfterPhoto, rep.ID)},
				},
			},
		}
	}

	_, _ = h.bot.SendMessage(ctx, SendMessageRequest{
		ChatID:           msg.Chat.ID,
		ReplyToMessageID: msg.MessageID,
		Text: fmt.Sprintf(
			"Foto AFTER untuk tiket %s berhasil disimpan (%s, total %d foto After tersimpan).\nTekan tombol Selesai di bawah untuk menandai perbaikan selesai.",
			ticketLabel, savedAtt.MimeType, afterCount,
		),
		ReplyMarkup: completeMarkup,
	})
}

func selectAfterFile(msg *Message, maxBytes int64) (fileID string, filename string, declaredSize int64) {
	if len(msg.Photo) > 0 {
		// Telegram sends PhotoSize ascending by resolution; pick the largest within maxBytes.
		for i := len(msg.Photo) - 1; i >= 0; i-- {
			p := msg.Photo[i]
			if p.FileID != "" && (p.FileSize == 0 || p.FileSize <= maxBytes) {
				return p.FileID, "after_telegram.jpg", p.FileSize
			}
		}
		return "", "", 0
	}
	if msg.Document != nil && msg.Document.FileID != "" {
		if msg.Document.FileSize > maxBytes {
			return "", "", 0
		}
		name := strings.TrimSpace(msg.Document.FileName)
		if name == "" {
			name = "after_telegram.jpg"
		}
		return msg.Document.FileID, name, msg.Document.FileSize
	}
	return "", "", 0
}

func (h *Handler) requireActiveTechnician(ctx context.Context, telegramUserID int64) (technician.Technician, error) {
	tech, err := h.techSvc.GetByTelegramUserID(ctx, telegramUserID)
	if err != nil {
		return technician.Technician{}, err
	}
	if !tech.IsActive || tech.OnboardingStatus != technician.OnboardingActive {
		return technician.Technician{}, technician.ErrTechnicianInactive
	}
	return tech, nil
}

func (h *Handler) privateChatID(tech technician.Technician, fallbackUserID int64) int64 {
	if tech.TelegramPrivateChatID != nil && *tech.TelegramPrivateChatID != 0 {
		return *tech.TelegramPrivateChatID
	}
	return fallbackUserID
}

func (h *Handler) syncGroupMessage(ctx context.Context, origMsg *Message, rep report.Report, statusNote string, claimable bool) {
	if origMsg == nil || origMsg.Chat.Type == "private" {
		return
	}
	updatedText := FormatGroupStatusMessage(rep, statusNote)
	markup := GroupDispatchKeyboard(rep.ID, rep.Location.MapsURL, claimable)

	var err error
	if len(origMsg.Photo) > 0 {
		err = h.bot.EditMessageCaption(ctx, EditMessageCaptionRequest{
			ChatID:      origMsg.Chat.ID,
			MessageID:   origMsg.MessageID,
			Caption:     updatedText,
			ReplyMarkup: markup,
		})
	} else {
		err = h.bot.EditMessageText(ctx, EditMessageTextRequest{
			ChatID:                origMsg.Chat.ID,
			MessageID:             origMsg.MessageID,
			Text:                  updatedText,
			DisableWebPagePreview: true,
			ReplyMarkup:           markup,
		})
	}
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.IsNotModified() {
			return
		}
		_ = h.bot.EditMessageReplyMarkup(ctx, origMsg.Chat.ID, origMsg.MessageID, markup)
	}
}

func (h *Handler) syncTrackedGroupMessages(ctx context.Context, rep report.Report, statusNote string) {
	if h.sentLookup == nil {
		return
	}
	sentList, err := h.sentLookup.ListSentTelegramByReport(ctx, rep.ID)
	if err != nil {
		return
	}
	updatedText := FormatGroupStatusMessage(rep, statusNote)
	markup := GroupDispatchKeyboard(rep.ID, rep.Location.MapsURL, false)
	for _, n := range sentList {
		if n.RecipientChatID == nil || n.TelegramMessageID == nil {
			continue
		}
		var payload dispatch.DispatchPayload
		_ = json.Unmarshal(n.Payload, &payload)
		if payload.BeforePhotoKey != "" {
			if editErr := h.bot.EditMessageCaption(ctx, EditMessageCaptionRequest{
				ChatID:      *n.RecipientChatID,
				MessageID:   *n.TelegramMessageID,
				Caption:     updatedText,
				ReplyMarkup: markup,
			}); editErr != nil {
				_ = h.bot.EditMessageText(ctx, EditMessageTextRequest{
					ChatID:                *n.RecipientChatID,
					MessageID:             *n.TelegramMessageID,
					Text:                  updatedText,
					DisableWebPagePreview: true,
					ReplyMarkup:           markup,
				})
			}
		} else {
			_ = h.bot.EditMessageText(ctx, EditMessageTextRequest{
				ChatID:                *n.RecipientChatID,
				MessageID:             *n.TelegramMessageID,
				Text:                  updatedText,
				DisableWebPagePreview: true,
				ReplyMarkup:           markup,
			})
		}
	}
}

func (h *Handler) replyText(ctx context.Context, chatID int64, replyToMsgID int64, text string) {
	_, err := h.bot.SendMessage(ctx, SendMessageRequest{
		ChatID:                chatID,
		ReplyToMessageID:      replyToMsgID,
		Text:                  text,
		DisableWebPagePreview: true,
	})
	if err != nil && h.logger != nil {
		h.logger.WarnContext(ctx, "telegram replyText failed",
			slog.Int64("chat_id", chatID),
			slog.String("error", err.Error()),
		)
	}
}
