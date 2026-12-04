package report

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/internal/storage"
	"ilapor/backend/migrations"
)

var (
	validJPEGBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0xFF, 0xD9}
	validPNGBytes  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R', 0x00}
	validMP4Bytes  = []byte{
		0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm',
		0x00, 0x00, 0x02, 0x00, 'i', 's', 'o', 'm', 'm', 'p', '4', '2',
		0x00, 0x00, 0x00, 0x10, 'm', 'd', 'a', 't', 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
	}
	validWebMBytes = []byte{
		0x1A, 0x45, 0xDF, 0xA3, 0x93,
		0x42, 0x86, 0x81, 0x01,
		0x42, 0xF7, 0x81, 0x01,
		0x42, 0xF2, 0x81, 0x04,
		0x42, 0x82, 0x84, 'w', 'e', 'b', 'm',
		0x18, 0x53, 0x80, 0x67, 0x84, 0xEC, 0x82, 0x00, 0x00,
	}
)

// TestCanTransitionTableDriven verifies every permitted and forbidden state transition in the Report state machine.
func TestCanTransitionTableDriven(t *testing.T) {
	allStatuses := []string{
		StatusSubmitted,
		StatusNeedsReview,
		StatusDispatched,
		StatusAssigned,
		StatusInProgress,
		StatusCompleted,
		StatusRejected,
	}

	expectedAllowed := map[string]map[string]bool{
		StatusSubmitted: {
			StatusDispatched:  true,
			StatusNeedsReview: true,
			StatusRejected:    true,
		},
		StatusNeedsReview: {
			StatusDispatched: true,
			StatusRejected:   true,
		},
		StatusDispatched: {
			StatusAssigned: true,
			StatusRejected: true,
		},
		StatusAssigned: {
			StatusInProgress: true,
			StatusDispatched: true,
		},
		StatusInProgress: {
			StatusCompleted:  true,
			StatusDispatched: true,
		},
		StatusCompleted: {
			StatusDispatched: true,
		},
		StatusRejected: {},
	}

	for _, from := range allStatuses {
		for _, to := range allStatuses {
			want := expectedAllowed[from][to]
			t.Run(from+"_to_"+to, func(t *testing.T) {
				if got := CanTransition(from, to); got != want {
					t.Fatalf("CanTransition(%q, %q) = %v, want %v", from, to, got, want)
				}
			})
		}
	}
}

// memoryReportStore implements Store and auth.Store in memory for unit & compensation testing.
type memoryReportStore struct {
	mu       sync.Mutex
	users    map[string]auth.User
	byEmail  map[string]string
	sessions map[string]auth.Session
	techs    map[string]struct {
		id, userID, fullName, spec string
		isActive                   bool
	}
	techByUser  map[string]string
	reports     map[string]Report
	attachments map[string][]attachment.Attachment
	history     map[string][]StatusHistoryEntry
	changes     map[string][]ClassificationChangeEntry
	activeAssgn map[string]string // report_id -> tech_id
	nextTicket  int64
	forceCreate error
}

func newMemoryReportStore() *memoryReportStore {
	return &memoryReportStore{
		users:    make(map[string]auth.User),
		byEmail:  make(map[string]string),
		sessions: make(map[string]auth.Session),
		techs: make(map[string]struct {
			id, userID, fullName, spec string
			isActive                   bool
		}),
		techByUser:  make(map[string]string),
		reports:     make(map[string]Report),
		attachments: make(map[string][]attachment.Attachment),
		history:     make(map[string][]StatusHistoryEntry),
		changes:     make(map[string][]ClassificationChangeEntry),
		activeAssgn: make(map[string]string),
	}
}

func (m *memoryReportStore) SetForceCreateErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forceCreate = err
}

func (m *memoryReportStore) CreateUser(_ context.Context, email, passwordHash, fullName, role string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	norm := strings.ToLower(strings.TrimSpace(email))
	if _, ok := m.byEmail[norm]; ok {
		return auth.User{}, auth.ErrEmailTaken
	}
	now := time.Now().UTC()
	u := auth.User{
		ID:           fmt.Sprintf("00000000-0000-4000-8000-%012d", len(m.users)+1),
		Email:        norm,
		PasswordHash: passwordHash,
		FullName:     fullName,
		Role:         role,
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.users[u.ID] = u
	m.byEmail[norm] = u.ID
	return u, nil
}

func (m *memoryReportStore) SeedAdminIdempotent(ctx context.Context, email, passwordHash, fullName string) (bool, auth.User, error) {
	u, err := m.CreateUser(ctx, email, passwordHash, fullName, auth.RoleAdmin)
	if err != nil {
		return false, auth.User{}, err
	}
	return true, u, nil
}

func (m *memoryReportStore) GetUserByEmail(_ context.Context, email string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return auth.User{}, auth.ErrInvalidCredentials
	}
	return m.users[id], nil
}

func (m *memoryReportStore) GetUserByID(_ context.Context, id string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return auth.User{}, auth.ErrSessionNotFound
	}
	return u, nil
}

func (m *memoryReportStore) CreateSession(_ context.Context, s auth.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[hex.EncodeToString(s.TokenHash)] = s
	return nil
}

func (m *memoryReportStore) GetSessionWithUser(_ context.Context, tokenHash []byte) (auth.Session, auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[hex.EncodeToString(tokenHash)]
	if !ok {
		return auth.Session{}, auth.User{}, auth.ErrSessionNotFound
	}
	u, ok := m.users[s.UserID]
	if !ok {
		return auth.Session{}, auth.User{}, auth.ErrSessionNotFound
	}
	return s, u, nil
}

func (m *memoryReportStore) DeleteSession(_ context.Context, tokenHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hex.EncodeToString(tokenHash))
	return nil
}

func (m *memoryReportStore) AddTechnician(userID, techID, fullName, spec string, isActive bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.techs[techID] = struct {
		id, userID, fullName, spec string
		isActive                   bool
	}{
		id: techID, userID: userID, fullName: fullName, spec: spec, isActive: isActive,
	}
	if userID != "" {
		m.techByUser[userID] = techID
	}
}

func (m *memoryReportStore) AddAfterAttachment(reportID, techID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	att := attachment.Attachment{
		ID:                     fmt.Sprintf("att-after-%d", len(m.attachments[reportID])+1),
		ReportID:               reportID,
		Kind:                   attachment.KindAfter,
		StorageKey:             "after/mock.jpg",
		MimeType:               attachment.MimeJPEG,
		SizeBytes:              len(validJPEGBytes),
		Source:                 attachment.SourceWeb,
		UploadedByTechnicianID: &techID,
		CreatedAt:              time.Now().UTC(),
	}
	att.PopulateURL()
	m.attachments[reportID] = append(m.attachments[reportID], att)
}

func (m *memoryReportStore) CreateWithBeforeAttachmentsTx(_ context.Context, in CreateReportTxInput) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceCreate != nil {
		return Report{}, m.forceCreate
	}
	m.nextTicket++
	repID := fmt.Sprintf("10000000-0000-4000-8000-%012d", m.nextTicket)
	rep := Report{
		ID:           repID,
		TicketNumber: m.nextTicket,
		ReporterID:   in.ReporterID,
		Description:  in.Description,
		LocationNote: in.LocationNote,
		Latitude:     in.Latitude,
		Longitude:    in.Longitude,
		GPSAccuracyM: in.GPSAccuracyM,
		Status:       StatusSubmitted,
		AIStatus:     AIStatusPending,
		CreatedAt:    in.Now,
		UpdatedAt:    in.Now,
	}
	atts := make([]attachment.Attachment, 0, len(in.Attachments))
	for i, rec := range in.Attachments {
		a := attachment.Attachment{
			ID:               fmt.Sprintf("att-%s-%d", repID, i+1),
			ReportID:         repID,
			Kind:             attachment.KindBefore,
			StorageKey:       rec.StorageKey,
			OriginalFilename: rec.OriginalFilename,
			MimeType:         rec.MimeType,
			SizeBytes:        rec.SizeBytes,
			SHA256:           rec.SHA256,
			Source:           rec.Source,
			UploadedByUserID: rec.UploadedByUserID,
			CreatedAt:        in.Now,
		}
		a.PopulateURL()
		atts = append(atts, a)
	}
	rep.Attachments = atts
	rep.PopulateComputed(in.Now)
	m.reports[repID] = rep
	m.attachments[repID] = atts
	initNote := "Laporan dibuat oleh pelapor."
	m.history[repID] = append(m.history[repID], StatusHistoryEntry{
		ID:          1,
		ReportID:    repID,
		FromStatus:  nil,
		ToStatus:    StatusSubmitted,
		ActorType:   ActorReporter,
		ActorUserID: &in.ReporterID,
		Note:        &initNote,
		CreatedAt:   in.Now,
	})
	return rep, nil
}

func (m *memoryReportStore) GetByID(_ context.Context, reportID string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.AssignedTechnicianID != nil {
		if t, ok := m.techs[*rep.AssignedTechnicianID]; ok {
			rep.AssignedTechnicianName = t.fullName
			rep.AssignedTechnicianSpec = t.spec
		}
	}
	rep.Attachments = append([]attachment.Attachment(nil), m.attachments[reportID]...)
	rep.PopulateComputed(now)
	return rep, nil
}

func (m *memoryReportStore) List(_ context.Context, filter ListFilter) ([]Report, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matched []Report
	for _, rep := range m.reports {
		if filter.ReporterID != nil && rep.ReporterID != *filter.ReporterID {
			continue
		}
		if filter.AssignedTechnicianID != nil && (rep.AssignedTechnicianID == nil || *rep.AssignedTechnicianID != *filter.AssignedTechnicianID) {
			continue
		}
		if filter.Status != "" && rep.Status != filter.Status {
			continue
		}
		if filter.AIStatus != "" && rep.AIStatus != filter.AIStatus {
			continue
		}
		if filter.Category != "" && (rep.LocationCategory == nil || *rep.LocationCategory != filter.Category) {
			continue
		}
		if filter.Priority != nil && (rep.PriorityScore == nil || *rep.PriorityScore != *filter.Priority) {
			continue
		}
		rep.PopulateComputed(filter.Now)
		if filter.SLABreached != nil {
			breached := rep.ReviewBreached || rep.ResponseBreached || rep.ResolutionBreached
			if breached != *filter.SLABreached {
				continue
			}
		}
		matched = append(matched, rep)
	}
	total := len(matched)
	offset := (filter.Page - 1) * filter.PageSize
	if offset >= total {
		return []Report{}, total, nil
	}
	end := offset + filter.PageSize
	if end > total {
		end = total
	}
	return matched[offset:end], total, nil
}

func (m *memoryReportStore) ListHistory(_ context.Context, reportID string) ([]StatusHistoryEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]StatusHistoryEntry(nil), m.history[reportID]...), nil
}

func (m *memoryReportStore) ListClassificationChanges(_ context.Context, reportID string) ([]ClassificationChangeEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ClassificationChangeEntry(nil), m.changes[reportID]...), nil
}

func (m *memoryReportStore) GetTechnicianAccessByUserID(_ context.Context, userID string) (string, string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tid, ok := m.techByUser[userID]
	if !ok {
		return "", "", false, ErrForbiddenReportAccess
	}
	t := m.techs[tid]
	return t.id, t.spec, t.isActive, nil
}

func (m *memoryReportStore) HasActiveAssignment(_ context.Context, reportID string, techID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeAssgn[reportID] == techID, nil
}

func (m *memoryReportStore) UpdateLocationTx(_ context.Context, in UpdateLocationInput) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[in.ReportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.ReporterID != in.ReporterID {
		return Report{}, ErrForbiddenReportAccess
	}
	if rep.Status != StatusSubmitted && rep.Status != StatusNeedsReview {
		return Report{}, ErrInvalidTransition
	}
	rep.LocationNote = in.LocationNote
	rep.Latitude = in.Latitude
	rep.Longitude = in.Longitude
	rep.GPSAccuracyM = in.GPSAccuracyM
	rep.UpdatedAt = in.Now
	rep.PopulateComputed(in.Now)
	m.reports[in.ReportID] = rep
	return rep, nil
}

func (m *memoryReportStore) MarkNeedsReviewTx(_ context.Context, reportID string, policy SLAPolicy, note string, now time.Time) (bool, Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return false, Report{}, ErrReportNotFound
	}
	if rep.Status != StatusSubmitted || rep.CategorySource != nil || rep.PrioritySource != nil {
		rep.PopulateComputed(now)
		return false, rep, nil
	}
	fromSt := rep.Status
	rep.Status = StatusNeedsReview
	rep.AIStatus = AIStatusFailed
	rep.LocationCategory = nil
	rep.PriorityScore = nil
	rep.NeedsReviewAt = &now
	revDue := policy.ReviewDueAt(now)
	rep.ReviewDueAt = &revDue
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep
	n := note
	if n == "" {
		n = "Analisis AI gagal; menunggu klasifikasi manual admin."
	}
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:         int64(len(m.history[reportID]) + 1),
		ReportID:   reportID,
		FromStatus: &fromSt,
		ToStatus:   StatusNeedsReview,
		ActorType:  ActorSystem,
		Note:       &n,
		CreatedAt:  now,
	})
	return true, rep, nil
}

func (m *memoryReportStore) ApplyAIClassificationTx(_ context.Context, in AIClassificationTxInput, policy SLAPolicy) (bool, Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[in.ReportID]
	if !ok {
		return false, Report{}, ErrReportNotFound
	}
	if rep.Status != StatusSubmitted || rep.CategorySource != nil || rep.PrioritySource != nil {
		rep.PopulateComputed(in.Now)
		return false, rep, nil
	}
	fromSt := rep.Status
	cat := in.LocationCategory
	prio := in.PriorityScore
	src := SourceAI
	sum := in.DamageSummary
	rsn := in.PriorityReason
	respDue, resDue := policy.DueDates(prio, rep.CreatedAt)

	rep.LocationCategory = &cat
	rep.CategorySource = &src
	rep.PriorityScore = &prio
	rep.PrioritySource = &src
	rep.DamageSummary = &sum
	rep.PriorityReason = &rsn
	rep.AIStatus = AIStatusCompleted
	rep.Status = StatusDispatched
	rep.DispatchedAt = &in.Now
	rep.ResponseDueAt = &respDue
	rep.ResolutionDueAt = &resDue
	rep.UpdatedAt = in.Now
	rep.PopulateComputed(in.Now)
	m.reports[in.ReportID] = rep

	note := fmt.Sprintf("Klasifikasi AI selesai (%s, P%d) dan laporan diteruskan ke teknisi.", cat, prio)
	m.history[in.ReportID] = append(m.history[in.ReportID], StatusHistoryEntry{
		ID:         int64(len(m.history[in.ReportID]) + 1),
		ReportID:   in.ReportID,
		FromStatus: &fromSt,
		ToStatus:   StatusDispatched,
		ActorType:  ActorSystem,
		Note:       &note,
		CreatedAt:  in.Now,
	})
	return true, rep, nil
}

func (m *memoryReportStore) AdminSetClassificationTx(_ context.Context, in AdminClassificationTxInput, policy SLAPolicy) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[in.ReportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.Status == StatusCompleted || rep.Status == StatusRejected {
		return Report{}, ErrInvalidTransition
	}

	m.changes[in.ReportID] = append(m.changes[in.ReportID], ClassificationChangeEntry{
		ID:                  int64(len(m.changes[in.ReportID]) + 1),
		ReportID:            in.ReportID,
		OldLocationCategory: rep.LocationCategory,
		NewLocationCategory: in.LocationCategory,
		OldPriorityScore:    rep.PriorityScore,
		NewPriorityScore:    in.PriorityScore,
		OldCategorySource:   rep.CategorySource,
		OldPrioritySource:   rep.PrioritySource,
		NewSource:           SourceAdmin,
		ChangedByUserID:     in.AdminUserID,
		Reason:              in.Reason,
		CreatedAt:           in.Now,
	})

	fromSt := rep.Status
	catChanged := rep.LocationCategory == nil || *rep.LocationCategory != in.LocationCategory
	switch rep.Status {
	case StatusNeedsReview, StatusSubmitted:
		rep.Status = StatusDispatched
		rep.DispatchedAt = &in.Now
		if rep.AIStatus == AIStatusPending || rep.AIStatus == AIStatusProcessing {
			rep.AIStatus = AIStatusSkipped
		}
	case StatusDispatched, StatusAssigned, StatusInProgress:
		if catChanged {
			delete(m.activeAssgn, in.ReportID)
			rep.AssignedTechnicianID = nil
			rep.Status = StatusDispatched
			rep.DispatchedAt = &in.Now
		}
	}

	cat := in.LocationCategory
	prio := in.PriorityScore
	src := SourceAdmin
	respDue, resDue := policy.DueDates(prio, rep.CreatedAt)
	rep.LocationCategory = &cat
	rep.CategorySource = &src
	rep.PriorityScore = &prio
	rep.PrioritySource = &src
	rep.ResponseDueAt = &respDue
	rep.ResolutionDueAt = &resDue
	rep.UpdatedAt = in.Now
	rep.PopulateComputed(in.Now)
	m.reports[in.ReportID] = rep

	note := fmt.Sprintf("Klasifikasi admin (%s, P%d): %s", cat, prio, in.Reason)
	m.history[in.ReportID] = append(m.history[in.ReportID], StatusHistoryEntry{
		ID:          int64(len(m.history[in.ReportID]) + 1),
		ReportID:    in.ReportID,
		FromStatus:  &fromSt,
		ToStatus:    rep.Status,
		ActorType:   ActorAdmin,
		ActorUserID: &in.AdminUserID,
		Note:        &note,
		CreatedAt:   in.Now,
	})
	return rep, nil
}

func (m *memoryReportStore) ClaimTx(_ context.Context, reportID string, technicianID string, via string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.techs[technicianID]
	if !ok || !t.isActive {
		return Report{}, ErrTechnicianNotActive
	}
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.LocationCategory != nil && *rep.LocationCategory != t.spec {
		return Report{}, ErrSpecializationMismatch
	}
	if rep.Status != StatusDispatched {
		return Report{}, ErrAlreadyClaimed
	}
	fromSt := rep.Status
	rep.Status = StatusAssigned
	rep.AssignedTechnicianID = &technicianID
	rep.AssignedAt = &now
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep
	m.activeAssgn[reportID] = technicianID

	note := fmt.Sprintf("Tugas diambil oleh teknisi via %s.", via)
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:                int64(len(m.history[reportID]) + 1),
		ReportID:          reportID,
		FromStatus:        &fromSt,
		ToStatus:          StatusAssigned,
		ActorType:         ActorTechnician,
		ActorTechnicianID: &technicianID,
		Note:              &note,
		CreatedAt:         now,
	})
	return rep, nil
}

func (m *memoryReportStore) StartWorkTx(_ context.Context, reportID string, technicianID string, userID *string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.techs[technicianID]
	if !ok || !t.isActive {
		return Report{}, ErrTechnicianNotActive
	}
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.AssignedTechnicianID == nil || *rep.AssignedTechnicianID != technicianID || m.activeAssgn[reportID] != technicianID {
		return Report{}, ErrForbiddenReportAccess
	}
	if rep.Status != StatusAssigned {
		return Report{}, ErrInvalidTransition
	}
	fromSt := rep.Status
	rep.Status = StatusInProgress
	rep.StartedAt = &now
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep

	note := "Teknisi mulai mengerjakan perbaikan."
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:                int64(len(m.history[reportID]) + 1),
		ReportID:          reportID,
		FromStatus:        &fromSt,
		ToStatus:          StatusInProgress,
		ActorType:         ActorTechnician,
		ActorUserID:       userID,
		ActorTechnicianID: &technicianID,
		Note:              &note,
		CreatedAt:         now,
	})
	return rep, nil
}

func (m *memoryReportStore) CompleteTx(_ context.Context, reportID string, technicianID string, userID *string, note string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.techs[technicianID]
	if !ok || !t.isActive {
		return Report{}, ErrTechnicianNotActive
	}
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.AssignedTechnicianID == nil || *rep.AssignedTechnicianID != technicianID || m.activeAssgn[reportID] != technicianID {
		return Report{}, ErrForbiddenReportAccess
	}
	if rep.Status != StatusInProgress {
		return Report{}, ErrInvalidTransition
	}
	hasAfter := false
	for _, a := range m.attachments[reportID] {
		if a.Kind == attachment.KindAfter {
			hasAfter = true
			break
		}
	}
	if !hasAfter {
		return Report{}, ErrAfterPhotoRequired
	}
	fromSt := rep.Status
	rep.Status = StatusCompleted
	rep.CompletedAt = &now
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep

	n := note
	if n == "" {
		n = "Perbaikan selesai dengan bukti foto After."
	}
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:                int64(len(m.history[reportID]) + 1),
		ReportID:          reportID,
		FromStatus:        &fromSt,
		ToStatus:          StatusCompleted,
		ActorType:         ActorTechnician,
		ActorUserID:       userID,
		ActorTechnicianID: &technicianID,
		Note:              &n,
		CreatedAt:         now,
	})
	return rep, nil
}

func (m *memoryReportStore) RejectTx(_ context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if !CanTransition(rep.Status, StatusRejected) {
		return Report{}, ErrInvalidTransition
	}
	fromSt := rep.Status
	rep.Status = StatusRejected
	if rep.AIStatus == AIStatusPending || rep.AIStatus == AIStatusProcessing {
		rep.AIStatus = AIStatusSkipped
	}
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep

	n := "Laporan ditolak admin: " + reason
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:          int64(len(m.history[reportID]) + 1),
		ReportID:    reportID,
		FromStatus:  &fromSt,
		ToStatus:    StatusRejected,
		ActorType:   ActorAdmin,
		ActorUserID: &adminUserID,
		Note:        &n,
		CreatedAt:   now,
	})
	return rep, nil
}

func (m *memoryReportStore) ReassignTx(_ context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.Status != StatusAssigned && rep.Status != StatusInProgress {
		return Report{}, ErrInvalidTransition
	}
	fromSt := rep.Status
	delete(m.activeAssgn, reportID)
	rep.Status = StatusDispatched
	rep.AssignedTechnicianID = nil
	rep.AssignedAt = nil
	rep.StartedAt = nil
	rep.DispatchedAt = &now
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep

	n := "Assignment dilepas oleh admin: " + reason
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:          int64(len(m.history[reportID]) + 1),
		ReportID:    reportID,
		FromStatus:  &fromSt,
		ToStatus:    StatusDispatched,
		ActorType:   ActorAdmin,
		ActorUserID: &adminUserID,
		Note:        &n,
		CreatedAt:   now,
	})
	return rep, nil
}

func (m *memoryReportStore) ReopenTx(_ context.Context, reportID string, adminUserID string, reason string, now time.Time) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep, ok := m.reports[reportID]
	if !ok {
		return Report{}, ErrReportNotFound
	}
	if rep.Status != StatusCompleted {
		return Report{}, ErrInvalidTransition
	}
	fromSt := rep.Status
	delete(m.activeAssgn, reportID)
	rep.Status = StatusDispatched
	rep.AssignedTechnicianID = nil
	rep.AssignedAt = nil
	rep.StartedAt = nil
	rep.CompletedAt = nil
	rep.DispatchedAt = &now
	rep.UpdatedAt = now
	rep.PopulateComputed(now)
	m.reports[reportID] = rep

	n := "Laporan dibuka kembali oleh admin: " + reason
	m.history[reportID] = append(m.history[reportID], StatusHistoryEntry{
		ID:          int64(len(m.history[reportID]) + 1),
		ReportID:    reportID,
		FromStatus:  &fromSt,
		ToStatus:    StatusDispatched,
		ActorType:   ActorAdmin,
		ActorUserID: &adminUserID,
		Note:        &n,
		CreatedAt:   now,
	})
	return rep, nil
}

func countDiskFiles(dir string) int {
	count := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".healthcheck-") || strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		count++
		return nil
	})
	return count
}

func buildReportMultipartRequest(
	t *testing.T,
	fields map[string]string,
	files []struct {
		name, mime string
		data       []byte
	},
	cookie *http.Cookie,
) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("WriteField(%s): %v", k, err)
		}
	}
	for _, f := range files {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="photos"; filename=%q`, f.name))
		if f.mime != "" {
			h.Set("Content-Type", f.mime)
		}
		part, err := mw.CreatePart(h)
		if err != nil {
			t.Fatalf("CreatePart: %v", err)
		}
		if _, err := part.Write(f.data); err != nil {
			t.Fatalf("Write file part: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/reports", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://localhost:3000")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func runReportTestSuite(
	t *testing.T,
	authStore auth.Store,
	repStore Store,
	seedTechnicians func(ctx context.Context, techClassUserID, techInfraUserID string) (techClassID, techInfraID string),
	addAfterPhoto func(ctx context.Context, reportID, techID string),
	setForceCreateErr func(err error),
) {
	t.Helper()
	uploadDir := t.TempDir()
	localStore, err := storage.NewLocalStorage(uploadDir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	authSvc := auth.NewService(authStore, clock.RealClock{}, 2*time.Hour)
	repSvc := NewService(repStore, localStore, clock.RealClock{}, DefaultSLAPolicy(), 2048, 3).WithVideoMaxBytes(6144)
	repHandler := NewHandler(repSvc, authSvc, logger)

	mux := http.NewServeMux()
	repHandler.RegisterRoutes(mux)
	server := httpx.StandardMiddleware(logger, auth.ValidateCSRFOrigin([]string{"http://localhost:3000"}, mux))

	ctx := context.Background()
	passHash, _ := bcrypt.GenerateFromPassword([]byte("StrongPass#2026!"), auth.BcryptCost)

	adminUser, _ := authStore.CreateUser(ctx, "admin.rep@campus.local", string(passHash), "Admin", auth.RoleAdmin)
	reporter1, _ := authStore.CreateUser(ctx, "rep1.rep@campus.local", string(passHash), "Reporter Satu", auth.RoleReporter)
	reporter2, _ := authStore.CreateUser(ctx, "rep2.rep@campus.local", string(passHash), "Reporter Dua", auth.RoleReporter)
	techClassUser, _ := authStore.CreateUser(ctx, "tech.class@campus.local", string(passHash), "Teknisi Kelas", auth.RoleTechnician)
	techInfraUser, _ := authStore.CreateUser(ctx, "tech.infra@campus.local", string(passHash), "Teknisi Infra", auth.RoleTechnician)

	techClassID, techInfraID := seedTechnicians(ctx, techClassUser.ID, techInfraUser.ID)
	_ = techInfraID

	loginCookie := func(email string) *http.Cookie {
		rawTok, _, _, err := authSvc.Login(ctx, email, "StrongPass#2026!", "test", "127.0.0.1")
		if err != nil {
			t.Fatalf("login(%s): %v", email, err)
		}
		return &http.Cookie{Name: auth.SessionCookieName, Value: rawTok}
	}

	adminCookie := loginCookie(adminUser.Email)
	rep1Cookie := loginCookie(reporter1.Email)
	rep2Cookie := loginCookie(reporter2.Email)
	techClassCookie := loginCookie(techClassUser.Email)
	techInfraCookie := loginCookie(techInfraUser.Email)

	doJSON := func(method, path string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
		var rdr io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			rdr = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rdr)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", "http://localhost:3000")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}

	var report1ID, report2ID string

	// 1. Reporter creates report with BEFORE photos + GPS + location_note (ignoring spoofed reporter_id)
	t.Run("1_reporter_creates_multipart_report_with_before_photos_and_gps", func(t *testing.T) {
		req := buildReportMultipartRequest(
			t,
			map[string]string{
				"description":    "Proyektor di ruang 3.04 tidak menyala sejak pagi, indikator merah berkedip.",
				"location_note":  "Gedung TULT lantai 3, ruang 3.04",
				"latitude":       "-6.973007",
				"longitude":      "107.630310",
				"gps_accuracy_m": "18.5",
				"reporter_id":    reporter2.ID, // Spoofed reporter_id MUST be ignored!
			},
			[]struct {
				name, mime string
				data       []byte
			}{
				{name: "../../proyektor1.jpg", mime: "image/jpeg", data: validJPEGBytes},
				{name: "proyektor2.png", mime: "image/png", data: validPNGBytes},
			},
			rep1Cookie,
		)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data Report `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.Status != StatusSubmitted || resp.Data.AIStatus != AIStatusPending {
			t.Fatalf("unexpected initial status: status=%q ai_status=%q", resp.Data.Status, resp.Data.AIStatus)
		}
		if resp.Data.ReporterID != reporter1.ID {
			t.Fatalf("spoofed reporter_id was accepted! got %q, want session user %q", resp.Data.ReporterID, reporter1.ID)
		}
		if len(resp.Data.Attachments) != 2 {
			t.Fatalf("expected 2 BEFORE attachments, got %d", len(resp.Data.Attachments))
		}
		if resp.Data.LocationCategory != nil || resp.Data.PriorityScore != nil {
			t.Fatalf("expected nil category & priority before AI/Admin classification, got %+v", resp.Data.Classification)
		}
		report1ID = resp.Data.ID
	})

	// 2. Validation errors on report creation & compensation cleanup on invalid file or DB failure
	t.Run("2_create_validation_and_file_compensation_on_failure", func(t *testing.T) {
		// Short description (< 10 chars)
		recShort := doJSON(http.MethodPost, "/api/v1/reports", map[string]any{
			"description":   "pendek",
			"location_note": "Ruang 101",
		}, rep1Cookie)
		if recShort.Code != http.StatusBadRequest {
			t.Fatalf("short description status = %d, want 400", recShort.Code)
		}

		// Missing both GPS and location_note ([D-14])
		recNoLoc := doJSON(http.MethodPost, "/api/v1/reports", map[string]any{
			"description": "AC kelas bocor cukup parah mengenai meja.",
		}, rep1Cookie)
		if recNoLoc.Code != http.StatusBadRequest {
			t.Fatalf("missing location status = %d, want 400", recNoLoc.Code)
		}

		// Reporter sends invalid location_category -> 400 VALIDATION_ERROR
		recInvalidCat := doJSON(http.MethodPost, "/api/v1/reports", map[string]any{
			"description":       "Lampu ruang diskusi redup dan berkedip.",
			"location_note":     "Gedung B Ruang 102",
			"location_category": "INVALID_UNKNOWN_CATEGORY",
		}, rep1Cookie)
		if recInvalidCat.Code != http.StatusBadRequest {
			t.Fatalf("invalid category on create status = %d, want 400 (body=%s)", recInvalidCat.Code, recInvalidCat.Body.String())
		}

		// Missing both photo and video evidence -> 400 VALIDATION_ERROR
		recNoEvidenceJSON := doJSON(http.MethodPost, "/api/v1/reports", map[string]any{
			"description":   "Lampu ruang kuliah berkedip terus sejak pagi hari.",
			"location_note": "Gedung B Ruang 103",
		}, rep1Cookie)
		if recNoEvidenceJSON.Code != http.StatusBadRequest {
			t.Fatalf("report without evidence (JSON) status = %d, want 400 (body=%s)", recNoEvidenceJSON.Code, recNoEvidenceJSON.Body.String())
		}
		noEvidenceMultiReq := buildReportMultipartRequest(
			t,
			map[string]string{
				"description":   "Lampu ruang kuliah berkedip terus sejak pagi hari.",
				"location_note": "Gedung B Ruang 103",
			},
			nil,
			rep1Cookie,
		)
		noEvidenceMultiRec := httptest.NewRecorder()
		server.ServeHTTP(noEvidenceMultiRec, noEvidenceMultiReq)
		if noEvidenceMultiRec.Code != http.StatusBadRequest {
			t.Fatalf("report without evidence (multipart) status = %d, want 400", noEvidenceMultiRec.Code)
		}

		// Exceeding max BEFORE attachments (4 photos > maxFiles=3) -> 400 VALIDATION_ERROR
		fourPhotosReq := buildReportMultipartRequest(
			t,
			map[string]string{
				"description":   "Papan tulis interaktif tidak merespons sentuhan.",
				"location_note": "Gedung A Ruang 105",
			},
			[]struct {
				name, mime string
				data       []byte
			}{
				{name: "p1.jpg", mime: "image/jpeg", data: validJPEGBytes},
				{name: "p2.jpg", mime: "image/jpeg", data: validJPEGBytes},
				{name: "p3.jpg", mime: "image/jpeg", data: validJPEGBytes},
				{name: "p4.jpg", mime: "image/jpeg", data: validJPEGBytes},
			},
			rep1Cookie,
		)
		fourPhotosRec := httptest.NewRecorder()
		server.ServeHTTP(fourPhotosRec, fourPhotosReq)
		if fourPhotosRec.Code != http.StatusBadRequest {
			t.Fatalf("4 photos (> maxFiles=3) status = %d, want 400", fourPhotosRec.Code)
		}

		// Invalid second file in multipart -> first file already written must be deleted by compensation
		filesBefore := countDiskFiles(uploadDir)
		badReq := buildReportMultipartRequest(
			t,
			map[string]string{
				"description":   "AC kelas mati total sejak pagi hari.",
				"location_note": "Gedung A Ruang 201",
			},
			[]struct {
				name, mime string
				data       []byte
			}{
				{name: "valid.jpg", mime: "image/jpeg", data: validJPEGBytes},
				{name: "fake.jpg", mime: "image/jpeg", data: []byte("not-an-image")},
			},
			rep1Cookie,
		)
		badRec := httptest.NewRecorder()
		server.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("invalid second photo status = %d, want 400", badRec.Code)
		}
		if got := countDiskFiles(uploadDir); got != filesBefore {
			t.Fatalf("orphan file left on disk after second file validation failure: before=%d after=%d", filesBefore, got)
		}

		// Simulated DB failure during CreateWithBeforeAttachmentsTx -> written files compensated
		if setForceCreateErr != nil {
			setForceCreateErr(errors.New("simulated DB failure during report creation"))
			defer setForceCreateErr(nil)

			dbFailReq := buildReportMultipartRequest(
				t,
				map[string]string{
					"description":   "Kabel proyektor putus di ruang kuliah.",
					"location_note": "Gedung A Ruang 205",
				},
				[]struct {
					name, mime string
					data       []byte
				}{
					{name: "photo.jpg", mime: "image/jpeg", data: validJPEGBytes},
				},
				rep1Cookie,
			)
			dbFailRec := httptest.NewRecorder()
			server.ServeHTTP(dbFailRec, dbFailReq)
			if dbFailRec.Code != http.StatusInternalServerError {
				t.Fatalf("DB failure status = %d, want 500", dbFailRec.Code)
			}
			if got := countDiskFiles(uploadDir); got != filesBefore {
				t.Fatalf("orphan file left on disk after DB transaction failure: before=%d after=%d", filesBefore, got)
			}
		}
	})

	// 3. Reporter 2 creates their own report (with MP4 video only); verify reporter isolation & mixed photo+video
	t.Run("3_reporter_isolation_on_list_and_detail", func(t *testing.T) {
		// Video-only report (3000 B > photo max 2048 B, <= video max 6144 B)
		videoPayload := append([]byte{}, validMP4Bytes...)
		videoPayload = append(videoPayload, bytes.Repeat([]byte{0x11}, 3000)...)
		req2 := buildReportMultipartRequest(
			t,
			map[string]string{
				"description":   "Jalan aspal depan gedung rektorat berlubang cukup dalam.",
				"location_note": "Jalan Utama Kampus dekat Gerbang Utara",
			},
			[]struct {
				name, mime string
				data       []byte
			}{
				{name: "jalan_berlubang.mp4", mime: "video/mp4", data: videoPayload},
			},
			rep2Cookie,
		)
		rec2 := httptest.NewRecorder()
		server.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusCreated {
			t.Fatalf("rep2 video-only create status = %d, want 201 (body=%s)", rec2.Code, rec2.Body.String())
		}
		var resp2 struct {
			Data Report `json:"data"`
		}
		_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
		if len(resp2.Data.Attachments) != 1 || resp2.Data.Attachments[0].MimeType != attachment.MimeMP4 {
			t.Fatalf("expected 1 video/mp4 attachment on rep2 report, got %+v", resp2.Data.Attachments)
		}
		report2ID = resp2.Data.ID

		// Reporter 1 lists reports -> sees ONLY report1ID
		list1 := doJSON(http.MethodGet, "/api/v1/reports", nil, rep1Cookie)
		if list1.Code != http.StatusOK {
			t.Fatalf("rep1 list status = %d", list1.Code)
		}
		var list1Body struct {
			Data []Report `json:"data"`
			Meta struct {
				Total int `json:"total"`
			} `json:"meta"`
		}
		_ = json.Unmarshal(list1.Body.Bytes(), &list1Body)
		if list1Body.Meta.Total != 1 || len(list1Body.Data) != 1 || list1Body.Data[0].ID != report1ID {
			t.Fatalf("rep1 should see only their own report (%s), got %+v", report1ID, list1Body)
		}

		// Reporter 1 attempts to view Reporter 2's report detail -> 403 FORBIDDEN
		forbidRec := doJSON(http.MethodGet, "/api/v1/reports/"+report2ID, nil, rep1Cookie)
		if forbidRec.Code != http.StatusForbidden {
			t.Fatalf("rep1 viewing rep2 report status = %d, want 403", forbidRec.Code)
		}

		// Admin lists all reports -> sees both report1ID and report2ID
		adminList := doJSON(http.MethodGet, "/api/v1/admin/reports", nil, adminCookie)
		if adminList.Code != http.StatusOK {
			t.Fatalf("admin list status = %d", adminList.Code)
		}
		var adminListBody struct {
			Meta struct {
				Total int `json:"total"`
			} `json:"meta"`
		}
		_ = json.Unmarshal(adminList.Body.Bytes(), &adminListBody)
		if adminListBody.Meta.Total != 2 {
			t.Fatalf("admin should see 2 total reports, got %d", adminListBody.Meta.Total)
		}

		// Non-admin (REPORTER) attempts to call admin classification endpoint -> 403 FORBIDDEN
		nonAdminClass := doJSON(http.MethodPatch, "/api/v1/admin/reports/"+report1ID+"/classification", map[string]any{
			"location_category": CategoryClassroom,
			"priority_score":    1,
			"reason":            "Percobaan eskalasi oleh reporter.",
		}, rep1Cookie)
		if nonAdminClass.Code != http.StatusForbidden {
			t.Fatalf("non-admin classification status = %d, want 403", nonAdminClass.Code)
		}

		// Invalid UUID in path -> 404 NOT_FOUND (never 500 pgx syntax error)
		invalidUUIDRec := doJSON(http.MethodGet, "/api/v1/reports/not-a-valid-uuid", nil, adminCookie)
		if invalidUUIDRec.Code != http.StatusNotFound {
			t.Fatalf("invalid UUID GET status = %d, want 404", invalidUUIDRec.Code)
		}
	})

	// 4. MarkNeedsReview (AI fails -> NEEDS_REVIEW with NULL category & NULL priority, never default 3)
	// followed by Admin manual classification -> DISPATCHED with audit trail ([D-22], [D-25])
	t.Run("4_needs_review_has_no_default_priority_and_admin_classifies_manually", func(t *testing.T) {
		applied, needsRevRep, err := repSvc.MarkNeedsReview(ctx, report2ID, "Gemini API timeout setelah 3 percobaan.")
		if err != nil || !applied {
			t.Fatalf("MarkNeedsReview: applied=%v err=%v", applied, err)
		}
		if needsRevRep.Status != StatusNeedsReview || needsRevRep.AIStatus != AIStatusFailed {
			t.Fatalf("unexpected NEEDS_REVIEW state: %+v", needsRevRep)
		}
		if needsRevRep.LocationCategory != nil || needsRevRep.PriorityScore != nil {
			t.Fatalf("NEEDS_REVIEW must keep category & priority NULL (no default 3), got cat=%v prio=%v",
				needsRevRep.LocationCategory, needsRevRep.PriorityScore)
		}
		if needsRevRep.ReviewDueAt == nil {
			t.Fatal("expected ReviewDueAt to be populated on NEEDS_REVIEW")
		}

		// Admin manually classifies report2ID as PUBLIC_INFRASTRUCTURE, P2
		recClass := doJSON(http.MethodPatch, "/api/v1/admin/reports/"+report2ID+"/classification", map[string]any{
			"location_category": CategoryPublicInfrastructure,
			"priority_score":    2,
			"reason":            "Lubang jalan di akses utama berisiko bagi pengendara motor.",
		}, adminCookie)
		if recClass.Code != http.StatusOK {
			t.Fatalf("admin classification status = %d, want 200 (body=%s)", recClass.Code, recClass.Body.String())
		}
		var classResp struct {
			Data Report `json:"data"`
		}
		_ = json.Unmarshal(recClass.Body.Bytes(), &classResp)
		if classResp.Data.Status != StatusDispatched ||
			classResp.Data.LocationCategory == nil || *classResp.Data.LocationCategory != CategoryPublicInfrastructure ||
			classResp.Data.PriorityScore == nil || *classResp.Data.PriorityScore != 2 ||
			classResp.Data.CategorySource == nil || *classResp.Data.CategorySource != SourceAdmin {
			t.Fatalf("unexpected admin classification result: %+v", classResp.Data)
		}

		// Late AI result arriving AFTER manual admin classification MUST NOT overwrite admin decision!
		lateApplied, afterLateRep, err := repSvc.ApplyAIClassification(ctx, AIClassificationInput{
			ReportID:         report2ID,
			LocationCategory: CategoryClassroom,
			PriorityScore:    5,
			DamageSummary:    "Late AI summary",
			PriorityReason:   "Late AI reason",
		})
		if err != nil {
			t.Fatalf("ApplyAIClassification late call err: %v", err)
		}
		if lateApplied {
			t.Fatal("expected late AI classification to be ignored (applied=false) after admin manual classification")
		}
		if *afterLateRep.LocationCategory != CategoryPublicInfrastructure || *afterLateRep.PriorityScore != 2 {
			t.Fatalf("late AI overwrote admin classification: %+v", afterLateRep)
		}
	})

	// 5. AI classifies report1ID (SUBMITTED -> DISPATCHED, CLASSROOM, P4) + Technician claim with specialization enforcement
	t.Run("5_ai_classification_and_technician_claim_with_specialization_check", func(t *testing.T) {
		applied, aiRep, err := repSvc.ApplyAIClassification(ctx, AIClassificationInput{
			ReportID:         report1ID,
			LocationCategory: CategoryClassroom,
			PriorityScore:    4,
			DamageSummary:    "Proyektor ruang kuliah tidak menyala karena gangguan modul daya.",
			PriorityReason:   "Mengganggu perkuliahan aktif di ruang kelas.",
		})
		if err != nil || !applied {
			t.Fatalf("ApplyAIClassification: applied=%v err=%v", applied, err)
		}
		if aiRep.Status != StatusDispatched || aiRep.ResponseDueAt == nil || aiRep.ResolutionDueAt == nil {
			t.Fatalf("expected DISPATCHED with SLA due dates, got %+v", aiRep)
		}

		// PUBLIC_INFRASTRUCTURE technician attempts to claim CLASSROOM report -> 403 SPECIALIZATION_MISMATCH
		wrongSpecRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/claim", nil, techInfraCookie)
		if wrongSpecRec.Code != http.StatusForbidden {
			t.Fatalf("wrong specialization claim status = %d, want 403 (body=%s)", wrongSpecRec.Code, wrongSpecRec.Body.String())
		}
		if !strings.Contains(wrongSpecRec.Body.String(), "SPECIALIZATION_MISMATCH") {
			t.Fatalf("expected SPECIALIZATION_MISMATCH code, got %s", wrongSpecRec.Body.String())
		}

		// CLASSROOM technician claims CLASSROOM report -> 200 OK (ASSIGNED)
		claimRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/claim", nil, techClassCookie)
		if claimRec.Code != http.StatusOK {
			t.Fatalf("valid claim status = %d, want 200 (body=%s)", claimRec.Code, claimRec.Body.String())
		}

		// Second claim attempt on already-claimed report -> 409 ALREADY_CLAIMED
		dupClaimRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/claim", nil, techClassCookie)
		if dupClaimRec.Code != http.StatusConflict {
			t.Fatalf("duplicate claim status = %d, want 409 (body=%s)", dupClaimRec.Code, dupClaimRec.Body.String())
		}

		// Admin reassigns report1ID (ASSIGNED -> DISPATCHED), releasing active assignment
		reassignRec := doJSON(http.MethodPost, "/api/v1/admin/reports/"+report1ID+"/reassign", map[string]any{
			"reason": "Teknisi sedang menangani insiden darurat lain.",
		}, adminCookie)
		if reassignRec.Code != http.StatusOK {
			t.Fatalf("admin reassign status = %d, want 200 (body=%s)", reassignRec.Code, reassignRec.Body.String())
		}

		// Re-claim so report1ID is ASSIGNED again for test 6
		reclaimRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/claim", nil, techClassCookie)
		if reclaimRec.Code != http.StatusOK {
			t.Fatalf("reclaim after reassign status = %d, want 200", reclaimRec.Code)
		}
	})

	// 6. Admin overrides category on ASSIGNED report -> releases active assignment & returns to DISPATCHED ([D-25])
	t.Run("6_admin_category_override_releases_assignment_and_records_audit", func(t *testing.T) {
		overrideRec := doJSON(http.MethodPatch, "/api/v1/admin/reports/"+report1ID+"/classification", map[string]any{
			"location_category": CategoryPublicInfrastructure,
			"priority_score":    1,
			"reason":            "Koreksi: kerusakan berasal dari panel listrik koridor utama gedung.",
		}, adminCookie)
		if overrideRec.Code != http.StatusOK {
			t.Fatalf("override status = %d, want 200 (body=%s)", overrideRec.Code, overrideRec.Body.String())
		}
		var overResp struct {
			Data Report `json:"data"`
		}
		_ = json.Unmarshal(overrideRec.Body.Bytes(), &overResp)
		if overResp.Data.Status != StatusDispatched || overResp.Data.AssignedTechnicianID != nil {
			t.Fatalf("expected report to return to DISPATCHED with nil assignee after category change, got %+v", overResp.Data)
		}

		// Admin switches it back to CLASSROOM P1 so techClass can re-claim and finish workflow
		backRec := doJSON(http.MethodPatch, "/api/v1/admin/reports/"+report1ID+"/classification", map[string]any{
			"location_category": CategoryClassroom,
			"priority_score":    1,
			"reason":            "Konfirmasi ulang: sub-panel berada di dalam ruang kelas 3.04.",
		}, adminCookie)
		if backRec.Code != http.StatusOK {
			t.Fatalf("re-classify status = %d", backRec.Code)
		}

		// Verify GET /api/v1/admin/reports/{id}/classification-changes returns 2 audit entries
		auditRec := doJSON(http.MethodGet, "/api/v1/admin/reports/"+report1ID+"/classification-changes", nil, adminCookie)
		if auditRec.Code != http.StatusOK {
			t.Fatalf("classification-changes status = %d", auditRec.Code)
		}
		var auditBody struct {
			Data []ClassificationChangeEntry `json:"data"`
		}
		_ = json.Unmarshal(auditRec.Body.Bytes(), &auditBody)
		if len(auditBody.Data) != 2 {
			t.Fatalf("expected 2 classification audit entries, got %d", len(auditBody.Data))
		}
	})

	// 7. Technician claims -> starts work (IN_PROGRESS) -> attempts complete without AFTER photo (409) -> adds AFTER photo -> completes (COMPLETED) -> Admin reopens
	t.Run("7_technician_start_complete_requires_after_photo_and_admin_reopen", func(t *testing.T) {
		claimRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/claim", nil, techClassCookie)
		if claimRec.Code != http.StatusOK {
			t.Fatalf("re-claim status = %d", claimRec.Code)
		}

		// Cannot complete directly from ASSIGNED (must be IN_PROGRESS) -> 409 INVALID_TRANSITION
		earlyComp := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/complete", nil, techClassCookie)
		if earlyComp.Code != http.StatusConflict {
			t.Fatalf("complete from ASSIGNED status = %d, want 409", earlyComp.Code)
		}

		// Start work (ASSIGNED -> IN_PROGRESS)
		startRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/start", nil, techClassCookie)
		if startRec.Code != http.StatusOK {
			t.Fatalf("start status = %d, want 200 (body=%s)", startRec.Code, startRec.Body.String())
		}

		// Attempt complete without AFTER photo -> 409 AFTER_PHOTO_REQUIRED
		noPhotoComp := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/complete", nil, techClassCookie)
		if noPhotoComp.Code != http.StatusConflict || !strings.Contains(noPhotoComp.Body.String(), "AFTER_PHOTO_REQUIRED") {
			t.Fatalf("expected 409 AFTER_PHOTO_REQUIRED, got %d (%s)", noPhotoComp.Code, noPhotoComp.Body.String())
		}

		// Attach AFTER photo and complete
		addAfterPhoto(ctx, report1ID, techClassID)
		compRec := doJSON(http.MethodPost, "/api/v1/technician/tasks/"+report1ID+"/complete", map[string]any{
			"note": "Modul daya proyektor telah diganti dan diuji menyala normal.",
		}, techClassCookie)
		if compRec.Code != http.StatusOK {
			t.Fatalf("complete status = %d, want 200 (body=%s)", compRec.Code, compRec.Body.String())
		}

		// Admin cannot reclassify a COMPLETED report -> 409 INVALID_TRANSITION
		classComp := doJSON(http.MethodPatch, "/api/v1/admin/reports/"+report1ID+"/classification", map[string]any{
			"location_category": CategoryClassroom,
			"priority_score":    2,
			"reason":            "Percobaan ubah setelah selesai.",
		}, adminCookie)
		if classComp.Code != http.StatusConflict {
			t.Fatalf("classify COMPLETED report status = %d, want 409", classComp.Code)
		}

		// Admin reopens COMPLETED report -> DISPATCHED
		reopenRec := doJSON(http.MethodPost, "/api/v1/admin/reports/"+report1ID+"/reopen", map[string]any{
			"reason": "Proyektor kembali mati setelah 10 menit digunakan.",
		}, adminCookie)
		if reopenRec.Code != http.StatusOK {
			t.Fatalf("reopen status = %d, want 200 (body=%s)", reopenRec.Code, reopenRec.Body.String())
		}

		// Verify full chronological status history
		histRec := doJSON(http.MethodGet, "/api/v1/reports/"+report1ID+"/history", nil, rep1Cookie)
		if histRec.Code != http.StatusOK {
			t.Fatalf("history status = %d, want 200", histRec.Code)
		}
		var histBody struct {
			Data []StatusHistoryEntry `json:"data"`
		}
		_ = json.Unmarshal(histRec.Body.Bytes(), &histBody)
		if len(histBody.Data) < 7 {
			t.Fatalf("expected at least 7 status history entries, got %d", len(histBody.Data))
		}
	})
}

func TestReportUnitSuite(t *testing.T) {
	mem := newMemoryReportStore()
	runReportTestSuite(
		t,
		mem,
		mem,
		func(_ context.Context, techClassUserID, techInfraUserID string) (string, string) {
			t1 := "20000000-0000-4000-8000-000000000001"
			t2 := "20000000-0000-4000-8000-000000000002"
			mem.AddTechnician(techClassUserID, t1, "Teknisi Kelas", CategoryClassroom, true)
			mem.AddTechnician(techInfraUserID, t2, "Teknisi Infra", CategoryPublicInfrastructure, true)
			return t1, t2
		},
		func(_ context.Context, reportID, techID string) {
			mem.AddAfterAttachment(reportID, techID)
		},
		mem.SetForceCreateErr,
	)
}

func TestReportPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL report integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDB, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL report test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL report test (DB unreachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_rep_" + hex.EncodeToString(rnd[:])

	if _, err := adminDB.Pool().Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schemaName)); err != nil {
		adminDB.Close()
		t.Fatalf("create isolated schema %s: %v", schemaName, err)
	}

	sep := "?"
	if strings.Contains(dbURL, "?") {
		sep = "&"
	}
	scopedDB, err := database.Open(ctx, dbURL+sep+"search_path="+schemaName)
	if err != nil {
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
		t.Fatalf("open scoped DB: %v", err)
	}
	defer func() {
		scopedDB.Close()
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
	}()

	migrator, err := database.NewMigratorFromFS(scopedDB.Pool(), migrations.Files)
	if err != nil {
		t.Fatalf("NewMigratorFromFS: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatalf("migrator.Up: %v", err)
	}

	authRepo := auth.NewRepository(scopedDB.Pool())
	repRepo := NewRepository(scopedDB)

	runReportTestSuite(
		t,
		authRepo,
		repRepo,
		func(ctx context.Context, techClassUserID, techInfraUserID string) (string, string) {
			var t1, t2 string
			if err := scopedDB.Pool().QueryRow(ctx, `
				INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
				VALUES ($1, 'Teknisi Kelas PG', 'CLASSROOM', true, 'ACTIVE')
				RETURNING id
			`, techClassUserID).Scan(&t1); err != nil {
				t.Fatalf("insert classroom technician: %v", err)
			}
			if err := scopedDB.Pool().QueryRow(ctx, `
				INSERT INTO technicians (user_id, full_name, specialization, is_active, onboarding_status)
				VALUES ($1, 'Teknisi Infra PG', 'PUBLIC_INFRASTRUCTURE', true, 'ACTIVE')
				RETURNING id
			`, techInfraUserID).Scan(&t2); err != nil {
				t.Fatalf("insert infra technician: %v", err)
			}
			return t1, t2
		},
		func(ctx context.Context, reportID, techID string) {
			_, err := scopedDB.Pool().Exec(ctx, `
				INSERT INTO report_attachments (
					report_id, kind, storage_key, original_filename, mime_type,
					size_bytes, sha256, source, uploaded_by_technician_id
				)
				VALUES ($1, 'AFTER', $2, 'after.jpg', 'image/jpeg', 18, $3, 'WEB', $4)
			`, reportID, "after/pg-"+reportID+".jpg", []byte("01234567890123456789012345678901"), techID)
			if err != nil {
				t.Fatalf("insert AFTER attachment in PG: %v", err)
			}
		},
		nil,
	)

	// Concurrency Test: 10 concurrent goroutines claiming the same DISPATCHED report -> exactly 1 succeeds (200), 9 get ErrAlreadyClaimed
	t.Run("8_postgres_concurrent_claim_10_goroutines_exactly_one_wins", func(t *testing.T) {
		uploadDir := t.TempDir()
		localStore, _ := storage.NewLocalStorage(uploadDir)
		svc := NewService(repRepo, localStore, clock.RealClock{}, DefaultSLAPolicy(), 2048, 3)

		var reporterID string
		_ = scopedDB.Pool().QueryRow(ctx, `SELECT id FROM users WHERE role = 'REPORTER' LIMIT 1`).Scan(&reporterID)
		reporter, _ := authRepo.GetUserByID(ctx, reporterID)

		locNote := "Gedung GKU Lantai 2 Ruang 204"
		rep, err := svc.Create(ctx, reporter, CreateReportInput{
			Description:  "AC ruang kuliah 204 mengeluarkan suara keras dan tidak dingin.",
			LocationNote: &locNote,
			Photos: []IncomingAttachment{
				{
					OriginalFilename: "ac_204.jpg",
					Reader:           bytes.NewReader(validJPEGBytes),
				},
			},
		})
		if err != nil {
			t.Fatalf("create report for concurrent claim: %v", err)
		}
		if _, _, err := svc.ApplyAIClassification(ctx, AIClassificationInput{
			ReportID:         rep.ID,
			LocationCategory: CategoryClassroom,
			PriorityScore:    3,
			DamageSummary:    "Kompresor atau kipas indoor AC bermasalah.",
			PriorityReason:   "Kenyamanan ruang kelas terganggu.",
		}); err != nil {
			t.Fatalf("ApplyAIClassification: %v", err)
		}

		const contenders = 10
		techIDs := make([]string, contenders)
		for i := 0; i < contenders; i++ {
			if err := scopedDB.Pool().QueryRow(ctx, `
				INSERT INTO technicians (full_name, specialization, is_active, onboarding_status)
				VALUES ($1, 'CLASSROOM', true, 'ACTIVE')
				RETURNING id
			`, fmt.Sprintf("Contender Tech %d", i+1)).Scan(&techIDs[i]); err != nil {
				t.Fatalf("insert contender tech %d: %v", i, err)
			}
		}

		startBarrier := make(chan struct{})
		errs := make([]error, contenders)
		var wg sync.WaitGroup
		for i := 0; i < contenders; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startBarrier
				_, errs[idx] = svc.Claim(ctx, rep.ID, techIDs[idx], ViaTelegram)
			}(i)
		}
		close(startBarrier)
		wg.Wait()

		wins := 0
		alreadyClaimed := 0
		for _, e := range errs {
			if e == nil {
				wins++
			} else if errors.Is(e, ErrAlreadyClaimed) {
				alreadyClaimed++
			} else {
				t.Fatalf("unexpected error during concurrent claim: %v", e)
			}
		}
		if wins != 1 || alreadyClaimed != contenders-1 {
			t.Fatalf("expected 1 winner and %d ErrAlreadyClaimed, got wins=%d alreadyClaimed=%d", contenders-1, wins, alreadyClaimed)
		}

		var activeCount int
		_ = scopedDB.Pool().QueryRow(ctx, `
			SELECT count(*) FROM report_assignments WHERE report_id = $1 AND released_at IS NULL
		`, rep.ID).Scan(&activeCount)
		if activeCount != 1 {
			t.Fatalf("expected exactly 1 active row in report_assignments, got %d", activeCount)
		}

		// Inactive technician claim attempt must be rejected with ErrTechnicianNotActive
		var inactiveTechID string
		if err := scopedDB.Pool().QueryRow(ctx, `
			INSERT INTO technicians (full_name, specialization, is_active, onboarding_status)
			VALUES ('Inactive Contender', 'CLASSROOM', false, 'DISABLED')
			RETURNING id
		`).Scan(&inactiveTechID); err != nil {
			t.Fatalf("insert inactive tech: %v", err)
		}
		if _, err := svc.Claim(ctx, rep.ID, inactiveTechID, ViaTelegram); !errors.Is(err, ErrTechnicianNotActive) {
			t.Fatalf("expected ErrTechnicianNotActive for disabled technician, got %v", err)
		}
	})
}
