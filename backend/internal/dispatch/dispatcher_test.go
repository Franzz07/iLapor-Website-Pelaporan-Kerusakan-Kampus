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
	groups map[string]technician.TelegramGroup
}

func (f fakeGroupLookup) GetActiveTelegramGroupForSpecialization(_ context.Context, spec string) (technician.TelegramGroup, error) {
	if g, ok := f.groups[spec]; ok {
		return g, nil
	}
	return technician.TelegramGroup{}, technician.ErrTelegramGroupNotFound
}

type recordingOutbox struct {
	entries []notification.EnqueueInput
	seen    map[string]bool
	failErr error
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
