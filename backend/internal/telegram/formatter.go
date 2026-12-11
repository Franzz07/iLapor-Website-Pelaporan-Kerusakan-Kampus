package telegram

import (
	"fmt"
	"strings"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/dispatch"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/technician"
)

// Callback action prefixes (kept to 1 char so "a:<36-char-uuid>" = 38 bytes <= Telegram's 64-byte limit).
const (
	ActionClaim      = "c"
	ActionDetail     = "d"
	ActionStartWork  = "s"
	ActionAfterPhoto = "a"
	ActionComplete   = "f"
)

var wibZone = time.FixedZone("WIB", 7*3600)

// FormatCallbackData encodes an action and report UUID into <= 64 bytes for Telegram inline buttons.
func FormatCallbackData(action, reportID string) string {
	return action + ":" + strings.TrimSpace(reportID)
}

// ParseCallbackData parses "<action>:<report_uuid>" and validates both action and UUID syntax.
func ParseCallbackData(raw string) (action string, reportID string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > 64 {
		return "", "", false
	}
	parts := strings.SplitN(trimmed, ":", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	act, repID := parts[0], parts[1]
	switch act {
	case ActionClaim, ActionDetail, ActionStartWork, ActionAfterPhoto, ActionComplete:
	default:
		return "", "", false
	}
	if !report.IsValidUUID(repID) {
		return "", "", false
	}
	return act, repID, true
}

// CategoryLabel converts a domain specialization/category constant to Indonesian display text.
func CategoryLabel(cat string) string {
	switch strings.TrimSpace(cat) {
	case technician.SpecializationClassroom:
		return "Ruang Kelas"
	case technician.SpecializationPublicInfrastructure:
		return "Infrastruktur Umum"
	default:
		return "-"
	}
}

// PriorityLabel formats priority 1..5 in Indonesian without em dashes.
func PriorityLabel(score int) string {
	switch score {
	case 5:
		return "5 - Kritis"
	case 4:
		return "4 - Tinggi"
	case 3:
		return "3 - Sedang"
	case 2:
		return "2 - Rendah"
	case 1:
		return "1 - Sangat Rendah"
	default:
		return "-"
	}
}

// StatusLabel converts a report status to Indonesian display text.
func StatusLabel(status string) string {
	switch strings.TrimSpace(status) {
	case report.StatusDispatched:
		return "Menunggu Teknisi (DISPATCHED)"
	case report.StatusAssigned:
		return "Ditugaskan (ASSIGNED)"
	case report.StatusInProgress:
		return "Sedang Dikerjakan (IN_PROGRESS)"
	case report.StatusCompleted:
		return "Selesai (COMPLETED)"
	case report.StatusNeedsReview:
		return "Perlu Tinjauan Admin (NEEDS_REVIEW)"
	case report.StatusRejected:
		return "Ditolak (REJECTED)"
	default:
		return status
	}
}

func formatWIB(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.In(wibZone).Format("02 Jan 2006 15:04 WIB")
}

func formatWIBString(rfc3339 *string) string {
	if rfc3339 == nil || strings.TrimSpace(*rfc3339) == "" {
		return "-"
	}
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*rfc3339))
	if err != nil {
		return "-"
	}
	return parsed.In(wibZone).Format("02 Jan 2006 15:04 WIB")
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

// FormatGroupDispatchMessage builds the technician group task notification.
// It deliberately excludes reporter PII and excludes "saran pemeriksaan awal" (api-design.md §4).
func FormatGroupDispatchMessage(p dispatch.DispatchPayload, statusNote string) string {
	loc := strings.TrimSpace(p.LocationNote)
	if loc == "" && p.MapsURL != "" {
		loc = "Lihat koordinat pada tombol Google Maps"
	}
	if loc == "" {
		loc = "-"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Laporan Baru %s\n", p.TicketCode)
	fmt.Fprintf(&b, "Prioritas : %s\n", PriorityLabel(p.PriorityScore))
	fmt.Fprintf(&b, "Kategori  : %s\n", CategoryLabel(p.LocationCategory))
	fmt.Fprintf(&b, "Ringkasan : %s\n", truncateText(p.DamageSummary, 280))
	fmt.Fprintf(&b, "Lokasi    : %s\n", truncateText(loc, 200))
	if due := formatWIBString(p.ResponseDueAt); due != "-" {
		fmt.Fprintf(&b, "Batas respons: %s\n", due)
	}
	if strings.TrimSpace(statusNote) != "" {
		fmt.Fprintf(&b, "\nStatus: %s", strings.TrimSpace(statusNote))
	}
	return truncateText(b.String(), 980)
}

// FormatGroupStatusMessage builds an updated group message from a Report after claim/start/complete.
func FormatGroupStatusMessage(rep report.Report, statusNote string) string {
	return FormatGroupDispatchMessage(dispatch.BuildDispatchPayload(rep), statusNote)
}

// GroupDispatchKeyboard constructs the inline buttons attached to a technician group notification.
func GroupDispatchKeyboard(reportID string, mapsURL string, claimable bool) *InlineKeyboardMarkup {
	var rows [][]InlineKeyboardButton
	if claimable {
		rows = append(rows, []InlineKeyboardButton{
			{Text: "Ambil/Terima Tugas", CallbackData: FormatCallbackData(ActionClaim, reportID)},
		})
	}
	secondRow := []InlineKeyboardButton{
		{Text: "Lihat Detail", CallbackData: FormatCallbackData(ActionDetail, reportID)},
	}
	if strings.TrimSpace(mapsURL) != "" {
		secondRow = append(secondRow, InlineKeyboardButton{
			Text: "Lihat Lokasi di Google Maps",
			URL:  strings.TrimSpace(mapsURL),
		})
	}
	rows = append(rows, secondRow)
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

// FormatReportDetailDM formats detailed non-PII report information sent to an authorized technician via DM.
func FormatReportDetailDM(rep report.Report) string {
	cat := "-"
	if rep.LocationCategory != nil {
		cat = CategoryLabel(*rep.LocationCategory)
	}
	prio := "-"
	if rep.PriorityScore != nil {
		prio = PriorityLabel(*rep.PriorityScore)
	}
	summary := rep.Description
	if rep.DamageSummary != nil && strings.TrimSpace(*rep.DamageSummary) != "" {
		summary = strings.TrimSpace(*rep.DamageSummary)
	}
	loc := "-"
	if rep.LocationNote != nil && strings.TrimSpace(*rep.LocationNote) != "" {
		loc = strings.TrimSpace(*rep.LocationNote)
	} else if rep.Location.MapsURL != "" {
		loc = "Koordinat GPS tersedia pada tombol Google Maps"
	}

	beforeCount, afterCount := 0, 0
	for _, att := range rep.Attachments {
		if att.Kind == attachment.KindBefore {
			beforeCount++
		} else if att.Kind == attachment.KindAfter {
			afterCount++
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Detail Laporan %s\n", rep.TicketCode)
	fmt.Fprintf(&b, "Status     : %s\n", StatusLabel(rep.Status))
	fmt.Fprintf(&b, "Kategori   : %s\n", cat)
	fmt.Fprintf(&b, "Prioritas  : %s\n", prio)
	fmt.Fprintf(&b, "Ringkasan  : %s\n", truncateText(summary, 350))
	fmt.Fprintf(&b, "Deskripsi  : %s\n", truncateText(rep.Description, 600))
	fmt.Fprintf(&b, "Lokasi     : %s\n", truncateText(loc, 250))
	if rep.ResponseDueAt != nil {
		fmt.Fprintf(&b, "Batas respons      : %s\n", formatWIB(rep.ResponseDueAt))
	}
	if rep.ResolutionDueAt != nil {
		fmt.Fprintf(&b, "Batas penyelesaian : %s\n", formatWIB(rep.ResolutionDueAt))
	}
	fmt.Fprintf(&b, "Lampiran   : %d bukti Before, %d foto After", beforeCount, afterCount)
	if rep.AssignedTechnicianName != "" {
		fmt.Fprintf(&b, "\nTeknisi    : %s", rep.AssignedTechnicianName)
	}
	return b.String()
}

// TechnicianTaskKeyboard builds DM workflow buttons matching the report's current state.
func TechnicianTaskKeyboard(rep report.Report) *InlineKeyboardMarkup {
	var rows [][]InlineKeyboardButton
	switch rep.Status {
	case report.StatusDispatched:
		rows = append(rows, []InlineKeyboardButton{
			{Text: "Ambil/Terima Tugas", CallbackData: FormatCallbackData(ActionClaim, rep.ID)},
		})
	case report.StatusAssigned:
		rows = append(rows, []InlineKeyboardButton{
			{Text: "Mulai Kerjakan", CallbackData: FormatCallbackData(ActionStartWork, rep.ID)},
		})
	case report.StatusInProgress:
		rows = append(rows, []InlineKeyboardButton{
			{Text: "Kirim Foto After", CallbackData: FormatCallbackData(ActionAfterPhoto, rep.ID)},
			{Text: "Selesai", CallbackData: FormatCallbackData(ActionComplete, rep.ID)},
		})
	}
	var navRow []InlineKeyboardButton
	if strings.TrimSpace(rep.Location.MapsURL) != "" {
		navRow = append(navRow, InlineKeyboardButton{
			Text: "Lihat Lokasi di Google Maps",
			URL:  strings.TrimSpace(rep.Location.MapsURL),
		})
	}
	if rep.Status != report.StatusCompleted {
		navRow = append(navRow, InlineKeyboardButton{
			Text:         "Lihat Detail",
			CallbackData: FormatCallbackData(ActionDetail, rep.ID),
		})
	}
	if len(navRow) > 0 {
		rows = append(rows, navRow)
	}
	if len(rows) == 0 {
		return nil
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}
