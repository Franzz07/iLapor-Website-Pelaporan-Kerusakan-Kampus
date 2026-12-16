package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/technician"
)

type fakeGroupLookup struct {
	groups    map[string]technician.TelegramGroup
	byPurpose map[string]technician.TelegramGroup
}

func (f fakeGroupLookup) GetActiveTelegramGroupForSpecialization(_ context.Context, spec string) (technician.TelegramGroup, error) {
	if g, ok := f.groups[spec]; ok {
		return g, nil
	}
	return technician.TelegramGroup{}, technician.ErrTelegramGroupNotFound
}

func (f fakeGroupLookup) GetActiveTelegramGroupByPurpose(_ context.Context, purpose string) (technician.TelegramGroup, error) {
	if g, ok := f.byPurpose[purpose]; ok {
		return g, nil
	}
	return technician.TelegramGroup{}, technician.ErrTelegramGroupNotFound
}

type recordingOutbox struct {
	entries      []notification.EnqueueInput
	inAppEntries []notification.EnqueueInput
	seen         map[string]bool
	failErr      error
}

func (r *recordingOutbox) Enqueue(_ context.Context, in notification.EnqueueInput) (bool, notification.Notification, error) {
	if r.failErr != nil {
		return false, notification.Notification{}, r.failErr
	}
	if r.seen == nil {
		r.seen = make(map[string]bool)
	}
	if r.seen[in.DedupeKey] {
		return false, notification.Notification{DedupeKey: in.DedupeKey}, nil
	}
	r.seen[in.DedupeKey] = true
	r.entries = append(r.entries, in)
	return true, notification.Notification{DedupeKey: in.DedupeKey}, nil
}

func (r *recordingOutbox) EnqueueInApp(_ context.Context, in notification.EnqueueInput) (bool, notification.Notification, error) {
	if r.failErr != nil {
		return false, notification.Notification{}, r.failErr
	}
	if r.seen == nil {
		r.seen = make(map[string]bool)
	}
	if r.seen[in.DedupeKey] {
		return false, notification.Notification{DedupeKey: in.DedupeKey}, nil
	}
	r.seen[in.DedupeKey] = true
	in.Channel = notification.ChannelInApp
	r.inAppEntries = append(r.inAppEntries, in)
	return true, notification.Notification{DedupeKey: in.DedupeKey}, nil
}

func TestDispatchRoutingBySpecializationAndPrivacy(t *testing.T) {
	classSpec := technician.SpecializationClassroom
	infraSpec := technician.SpecializationPublicInfrastructure
	groups := fakeGroupLookup{
		groups: map[string]technician.TelegramGroup{
			classSpec: {ID: "g-class", ChatID: -100111, Title: "Grup Kelas", Purpose: technician.GroupPurposeTechnician, Specialization: &classSpec, IsActive: true},
			infraSpec: {ID: "g-infra", ChatID: -100222, Title: "Grup Infra", Purpose: technician.GroupPurposeTechnician, Specialization: &infraSpec, IsActive: true},
		},
	}
	outbox := &recordingOutbox{}
	svc := NewService(groups, outbox, nil)

	dispatchedAt := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	prio := 4
	summary := "Proyektor mati di ruang 3.04"
	locNote := "Gedung TULT ruang 3.04"
	lat, lng := -6.973007, 107.630310

	repClass := report.Report{
		ID:               "11111111-1111-1111-1111-111111111111",
		TicketNumber:     12,
		TicketCode:       "ILP-000012",
		ReporterID:       "secret-reporter-uuid",
		Description:      "Proyektor mati sejak pagi",
		LocationNote:     &locNote,
		Latitude:         &lat,
		Longitude:        &lng,
		Status:           report.StatusDispatched,
		LocationCategory: &classSpec,
		PriorityScore:    &prio,
		DamageSummary:    &summary,
		DispatchedAt:     &dispatchedAt,
		Attachments: []attachment.Attachment{
			{Kind: attachment.KindBefore, MimeType: attachment.MimeMP4, StorageKey: "video/skip.mp4"},
			{Kind: attachment.KindBefore, MimeType: attachment.MimeJPEG, StorageKey: "photo/before.jpg"},
		},
	}

	if err := svc.EnqueueDispatched(context.Background(), repClass); err != nil {
		t.Fatalf("EnqueueDispatched CLASSROOM: %v", err)
	}
	// Second identical dispatch deduplicates
	if err := svc.EnqueueDispatched(context.Background(), repClass); err != nil {
		t.Fatalf("EnqueueDispatched duplicate: %v", err)
	}
	if len(outbox.entries) != 1 {
		t.Fatalf("outbox entries = %d, want 1", len(outbox.entries))
	}
	entry := outbox.entries[0]
	if entry.RecipientChatID == nil || *entry.RecipientChatID != -100111 {
		t.Fatalf("CLASSROOM routed to chat %v, want -100111", entry.RecipientChatID)
	}

	raw, _ := json.Marshal(entry.Payload)
	if strings.Contains(string(raw), "secret-reporter-uuid") {
		t.Fatalf("dispatch payload leaked reporter_id: %s", string(raw))
	}
	if strings.Contains(strings.ToLower(string(raw)), "saran pemeriksaan") {
		t.Fatalf("dispatch payload must not contain saran pemeriksaan awal: %s", string(raw))
	}

	var decoded DispatchPayload
	_ = json.Unmarshal(raw, &decoded)
	if decoded.BeforePhotoKey != "photo/before.jpg" {
		t.Fatalf("BeforePhotoKey = %q, want photo/before.jpg (video must be skipped)", decoded.BeforePhotoKey)
	}
	if !strings.Contains(decoded.MapsURL, "-6.973007,107.630310") {
		t.Fatalf("MapsURL = %q, want google maps coordinates", decoded.MapsURL)
	}

	// PUBLIC_INFRASTRUCTURE routes to -100222 only
	repInfra := repClass
	repInfra.ID = "22222222-2222-2222-2222-222222222222"
	repInfra.LocationCategory = &infraSpec
	if err := svc.EnqueueDispatched(context.Background(), repInfra); err != nil {
		t.Fatalf("EnqueueDispatched PUBLIC_INFRASTRUCTURE: %v", err)
	}
	if len(outbox.entries) != 2 || *outbox.entries[1].RecipientChatID != -100222 {
		t.Fatalf("PUBLIC_INFRASTRUCTURE routed to %+v, want -100222", outbox.entries)
	}

	// Missing group configuration does not fail report transitions
	emptySvc := NewService(fakeGroupLookup{}, outbox, nil)
	if err := emptySvc.EnqueueDispatched(context.Background(), repClass); err != nil {
		t.Fatalf("missing group must return nil, got %v", err)
	}

	// Outbox error returns error to caller (which report.Service handles best-effort)
	errSvc := NewService(groups, &recordingOutbox{failErr: errors.New("db busy")}, nil)
	if err := errSvc.EnqueueDispatched(context.Background(), repClass); err == nil {
		t.Fatal("expected outbox error to be returned")
	}
}

func TestAIFailedCriticalAndInAppNotifications(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	reviewDue := now.Add(15 * time.Minute)
	respDue := now.Add(15 * time.Minute)
	locNote := "Gedung TULT Lt 3"
	cat := report.CategoryClassroom
	p5 := 5
	p3 := 3

	// 1. AI_FAILED routes to ADMIN_ALERT with zero PII and deduplicates
	groupsFallback := fakeGroupLookup{
		byPurpose: map[string]technician.TelegramGroup{
			technician.GroupPurposeAdminAlert: {ID: "g-admin", ChatID: -100501, Title: "Admin Alert", Purpose: technician.GroupPurposeAdminAlert, IsActive: true},
		},
	}
	outbox := &recordingOutbox{}
	svc := NewService(groupsFallback, outbox, nil)

	needsReviewRep := report.Report{
		ID:            "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		TicketNumber:  77,
		TicketCode:    "ILP-000077",
		ReporterID:    "secret-reporter-1",
		Description:   "Lampu kelas berkedip dan bau gosong",
		LocationNote:  &locNote,
		Status:        report.StatusNeedsReview,
		NeedsReviewAt: &now,
		ReviewDueAt:   &reviewDue,
	}
	if err := svc.EnqueueAIFailed(context.Background(), needsReviewRep); err != nil {
		t.Fatalf("EnqueueAIFailed: %v", err)
	}
	if err := svc.EnqueueAIFailed(context.Background(), needsReviewRep); err != nil {
		t.Fatalf("EnqueueAIFailed duplicate: %v", err)
	}
	if len(outbox.entries) != 1 || outbox.entries[0].EventType != notification.EventAIFailed || *outbox.entries[0].RecipientChatID != -100501 {
		t.Fatalf("unexpected AI_FAILED entries: %+v", outbox.entries)
	}
	rawAI, _ := json.Marshal(outbox.entries[0].Payload)
	if strings.Contains(string(rawAI), "secret-reporter-1") || strings.Contains(string(rawAI), "\u2014") {
		t.Fatalf("AI_FAILED payload leaked PII or em dash: %s", string(rawAI))
	}

	// 2. CRITICAL_REPORT (P5) falls back to ADMIN_ALERT when ESCALATION is not configured
	critRep := report.Report{
		ID:               "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		TicketNumber:     78,
		TicketCode:       "ILP-000078",
		ReporterID:       "secret-reporter-2",
		Description:      "Korsleting listrik di panel kelas",
		LocationNote:     &locNote,
		Status:           report.StatusDispatched,
		LocationCategory: &cat,
		PriorityScore:    &p5,
		ResponseDueAt:    &respDue,
	}
	if err := svc.EnqueueCriticalReport(context.Background(), critRep); err != nil {
		t.Fatalf("EnqueueCriticalReport fallback: %v", err)
	}
	if len(outbox.entries) != 2 || outbox.entries[1].EventType != notification.EventCriticalReport || *outbox.entries[1].RecipientChatID != -100501 {
		t.Fatalf("expected CRITICAL_REPORT fallback to -100501, got %+v", outbox.entries)
	}
	// Non-P5 is ignored
	nonCrit := critRep
	nonCrit.ID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	nonCrit.PriorityScore = &p3
	if err := svc.EnqueueCriticalReport(context.Background(), nonCrit); err != nil {
		t.Fatalf("EnqueueCriticalReport P3: %v", err)
	}
	if len(outbox.entries) != 2 {
		t.Fatalf("P3 must not trigger CRITICAL_REPORT")
	}

	// 3. CRITICAL_REPORT routes to ESCALATION when configured
	groupsEsc := fakeGroupLookup{
		byPurpose: map[string]technician.TelegramGroup{
			technician.GroupPurposeAdminAlert: {ID: "g-admin", ChatID: -100501, Purpose: technician.GroupPurposeAdminAlert, IsActive: true},
			technician.GroupPurposeEscalation: {ID: "g-esc", ChatID: -100502, Purpose: technician.GroupPurposeEscalation, IsActive: true},
		},
	}
	outboxEsc := &recordingOutbox{}
	svcEsc := NewService(groupsEsc, outboxEsc, nil)
	if err := svcEsc.EnqueueCriticalReport(context.Background(), critRep); err != nil {
		t.Fatalf("EnqueueCriticalReport ESCALATION: %v", err)
	}
	if len(outboxEsc.entries) != 1 || *outboxEsc.entries[0].RecipientChatID != -100502 {
		t.Fatalf("expected CRITICAL_REPORT to ESCALATION (-100502), got %+v", outboxEsc.entries)
	}

	// 4. Reporter IN_APP notification is strictly scoped to ReporterID and deduplicated
	if err := svc.EnqueueReporterInApp(context.Background(), critRep, notification.EventReportDispatched, "Laporan diteruskan", "Sedang diproses teknisi.", "disp"); err != nil {
		t.Fatalf("EnqueueReporterInApp: %v", err)
	}
	if err := svc.EnqueueReporterInApp(context.Background(), critRep, notification.EventReportDispatched, "Laporan diteruskan", "Sedang diproses teknisi.", "disp"); err != nil {
		t.Fatalf("EnqueueReporterInApp duplicate: %v", err)
	}
	if len(outbox.inAppEntries) != 1 || outbox.inAppEntries[0].RecipientUserID == nil || *outbox.inAppEntries[0].RecipientUserID != "secret-reporter-2" {
		t.Fatalf("unexpected IN_APP entries: %+v", outbox.inAppEntries)
	}
}
