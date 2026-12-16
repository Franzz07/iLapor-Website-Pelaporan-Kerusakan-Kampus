package sla

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/technician"
)

var wibZone = time.FixedZone("WIB", 7*3600)

// Config controls the SLA 24/7 scanner loop timing, batching, and warning throttle.
type Config struct {
	ScanInterval time.Duration
	BatchSize    int
	WarnCooldown time.Duration
}

// ScanStats summarizes escalations queued and skipped during a single ScanOnce pass.
type ScanStats struct {
	ReviewEscalated     int
	P5ResponseEscalated int
	ResponseEscalated   int
	ResolutionEscalated int
	SkippedMissingGroup int
}

// TotalEscalated returns the total number of SLA escalations queued in a scan pass.
func (s ScanStats) TotalEscalated() int {
	return s.ReviewEscalated + s.P5ResponseEscalated + s.ResponseEscalated + s.ResolutionEscalated
}

// PrioritySummary summarizes SLA compliance counts for a single priority tier (1..5).
type PrioritySummary struct {
	PriorityScore           int      `json:"priority_score"`
	TotalReports            int      `json:"total_reports"`
	OpenReports             int      `json:"open_reports"`
	CompletedReports        int      `json:"completed_reports"`
	ResponseMet             int      `json:"response_met"`
	ResponseBreached        int      `json:"response_breached"`
	ResolutionMet           int      `json:"resolution_met"`
	ResolutionBreached      int      `json:"resolution_breached"`
	ResponseCompliancePct   *float64 `json:"response_compliance_pct"`
	ResolutionCompliancePct *float64 `json:"resolution_compliance_pct"`
}

// Summary represents the 24/7 calendar SLA compliance overview served by GET /api/v1/admin/sla/summary.
type Summary struct {
	EvaluatedAt             time.Time         `json:"evaluated_at"`
	From                    *time.Time        `json:"from,omitempty"`
	To                      *time.Time        `json:"to,omitempty"`
	TotalReports            int               `json:"total_reports"`
	OpenReports             int               `json:"open_reports"`
	CompletedReports        int               `json:"completed_reports"`
	NeedsReviewReports      int               `json:"needs_review_reports"`
	RejectedReports         int               `json:"rejected_reports"`
	ReviewBreached          int               `json:"review_breached"`
	ActiveBreachedReports   int               `json:"active_breached_reports"`
	ResponseMet             int               `json:"response_met"`
	ResponseBreached        int               `json:"response_breached"`
	ResolutionMet           int               `json:"resolution_met"`
	ResolutionBreached      int               `json:"resolution_breached"`
	ResponseCompliancePct   *float64          `json:"response_compliance_pct"`
	ResolutionCompliancePct *float64          `json:"resolution_compliance_pct"`
	ByPriority              []PrioritySummary `json:"by_priority"`
}

// Scanner periodically scans PostgreSQL for 24/7 SLA breaches and atomically stamps
// *_escalated_at, appends a SYSTEM timeline entry, and enqueues Telegram outbox alerts.
type Scanner struct {
	db     *database.DB
	clk    clock.Clock
	logger *slog.Logger
	cfg    Config

	warnMu   sync.Mutex
	lastWarn map[string]time.Time
}

// NewScanner constructs an SLA 24/7 scanner backed by PostgreSQL and the notification outbox.
func NewScanner(db *database.DB, clk clock.Clock, logger *slog.Logger, cfg Config) *Scanner {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if cfg.ScanInterval <= 0 {
		cfg.ScanInterval = 30 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 50
	}
	if cfg.WarnCooldown <= 0 {
		cfg.WarnCooldown = 5 * time.Minute
	}
	return &Scanner{
		db:       db,
		clk:      clk,
		logger:   logger,
		cfg:      cfg,
		lastWarn: make(map[string]time.Time),
	}
}

type targetGroup struct {
	ID      string
	ChatID  int64
	Title   string
	Purpose string
}

type breachCandidate struct {
	ID                    string
	TicketNumber          int64
	Status                string
	LocationCategory      *string
	PriorityScore         *int
	DamageSummary         *string
	Description           string
	LocationNote          *string
	ReviewDueAt           *time.Time
	ResponseDueAt         *time.Time
	ResolutionDueAt       *time.Time
	AssigneeName          *string
	AssigneePrivateChatID *int64
}

func (c breachCandidate) ticketCode() string {
	return report.FormatTicketCode(c.TicketNumber)
}

func (c breachCandidate) summaryText() string {
	if c.DamageSummary != nil && strings.TrimSpace(*c.DamageSummary) != "" {
		return truncateText(*c.DamageSummary, 240)
	}
	return truncateText(c.Description, 240)
}

func (c breachCandidate) locationText() string {
	if c.LocationNote != nil && strings.TrimSpace(*c.LocationNote) != "" {
		return truncateText(*c.LocationNote, 180)
	}
	return "-"
}

// RunLoop executes an immediate startup scan followed by periodic scans until ctx is cancelled.
func (s *Scanner) RunLoop(ctx context.Context) {
	s.runSafePass(ctx)

	ticker := time.NewTicker(s.cfg.ScanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runSafePass(ctx)
		}
	}
}

func (s *Scanner) runSafePass(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil && s.logger != nil {
			s.logger.ErrorContext(ctx, "recovered panic in SLA scanner pass", slog.Any("panic", rec))
		}
	}()

	stats, err := s.ScanOnce(ctx)
	if err != nil {
		if s.logger != nil && ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "SLA scanner pass failed", slog.String("error", err.Error()))
		}
		return
	}
	if stats.TotalEscalated() > 0 && s.logger != nil {
		s.logger.InfoContext(ctx, "SLA scanner queued escalations",
			slog.Int("review_escalated", stats.ReviewEscalated),
			slog.Int("p5_response_escalated", stats.P5ResponseEscalated),
			slog.Int("response_escalated", stats.ResponseEscalated),
			slog.Int("resolution_escalated", stats.ResolutionEscalated),
			slog.Int("skipped_missing_group", stats.SkippedMissingGroup),
		)
	}
}

// ScanOnce runs all 4 SLA breach rules once in independent atomic transactions.
func (s *Scanner) ScanOnce(ctx context.Context) (ScanStats, error) {
	var stats ScanStats
	now := s.clk.Now()

	reviewCount, reviewSkipped, err := s.scanManualReviewBreaches(ctx, now)
	if err != nil {
		return stats, err
	}
	stats.ReviewEscalated = reviewCount
	stats.SkippedMissingGroup += reviewSkipped

	p5Count, p5Skipped, err := s.scanP5ResponseBreaches(ctx, now)
	if err != nil {
		return stats, err
	}
	stats.P5ResponseEscalated = p5Count
	stats.SkippedMissingGroup += p5Skipped

	respCount, respSkipped, err := s.scanStandardResponseBreaches(ctx, now)
	if err != nil {
		return stats, err
	}
	stats.ResponseEscalated = respCount
	stats.SkippedMissingGroup += respSkipped

	resCount, resSkipped, err := s.scanResolutionBreaches(ctx, now)
	if err != nil {
		return stats, err
	}
	stats.ResolutionEscalated = resCount
	stats.SkippedMissingGroup += resSkipped

	return stats, nil
}

// Rule 1: Manual Review SLA (NEEDS_REVIEW > review_due_at) -> ADMIN_ALERT.
func (s *Scanner) scanManualReviewBreaches(ctx context.Context, now time.Time) (int, int, error) {
	escalated := 0
	skipped := 0

	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		candidates, err := queryCandidates(ctx, tx, `
			SELECT r.id, r.ticket_number, r.status, r.location_category, r.priority_score,
			       r.damage_summary, r.description, r.location_note,
			       r.review_due_at, r.response_due_at, r.resolution_due_at,
			       NULL::text, NULL::bigint
			  FROM reports r
			 WHERE r.status = 'NEEDS_REVIEW'
			   AND r.review_due_at IS NOT NULL
			   AND r.review_due_at < $1
			   AND r.review_escalated_at IS NULL
			 ORDER BY r.review_due_at ASC
			 FOR UPDATE OF r SKIP LOCKED
			 LIMIT $2
		`, now, s.cfg.BatchSize)
		if err != nil {
			return fmt.Errorf("query manual review SLA candidates: %w", err)
		}
		if len(candidates) == 0 {
			return nil
		}

		adminGroup, ok, err := findActiveGroupByPurpose(ctx, tx, technician.GroupPurposeAdminAlert)
		if err != nil {
			return err
		}
		if !ok {
			skipped = len(candidates)
			s.warnMissingGroup(ctx, "manual_review:ADMIN_ALERT", "ADMIN_ALERT group not configured; deferring manual review SLA escalation",
				slog.Int("pending_reports", len(candidates)),
			)
			return nil
		}
		s.clearWarn("manual_review:ADMIN_ALERT")

		for _, c := range candidates {
			tag, err := tx.Exec(ctx, `
				UPDATE reports
				   SET review_escalated_at = $2
				 WHERE id = $1
				   AND review_escalated_at IS NULL
			`, c.ID, now)
			if err != nil {
				return fmt.Errorf("stamp review_escalated_at for %s: %w", c.ID, err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}

			if err := insertEscalationHistory(ctx, tx, c.ID, c.Status,
				"Eskalasi SLA peninjauan manual dimasukkan ke antrean notifikasi.", now); err != nil {
				return err
			}

			repID := c.ID
			chatID := adminGroup.ChatID
			groupID := adminGroup.ID
			if _, _, err := notification.EnqueueWithQuerier(ctx, tx, now, notification.EnqueueInput{
				ReportID:        &repID,
				EventType:       notification.EventManualReviewSLABreach,
				Channel:         notification.ChannelTelegram,
				RecipientChatID: &chatID,
				TelegramGroupID: &groupID,
				Payload: map[string]any{
					"text": FormatManualReviewBreachMessage(c),
				},
				DedupeKey: fmt.Sprintf("sla:review:%s", c.ID),
			}); err != nil {
				return fmt.Errorf("enqueue manual review SLA alert for %s: %w", c.ID, err)
			}
			escalated++
		}
		return nil
	})
	return escalated, skipped, err
}

// Rule 2: P5 Response SLA (DISPATCHED, P5 > response_due_at) -> ESCALATION fallback ADMIN_ALERT ([D-18]).
func (s *Scanner) scanP5ResponseBreaches(ctx context.Context, now time.Time) (int, int, error) {
	escalated := 0
	skipped := 0

	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		candidates, err := queryCandidates(ctx, tx, `
			SELECT r.id, r.ticket_number, r.status, r.location_category, r.priority_score,
			       r.damage_summary, r.description, r.location_note,
			       r.review_due_at, r.response_due_at, r.resolution_due_at,
			       NULL::text, NULL::bigint
			  FROM reports r
			 WHERE r.status = 'DISPATCHED'
			   AND r.priority_score = 5
			   AND r.response_due_at IS NOT NULL
			   AND r.response_due_at < $1
			   AND r.response_escalated_at IS NULL
			 ORDER BY r.response_due_at ASC
			 FOR UPDATE OF r SKIP LOCKED
			 LIMIT $2
		`, now, s.cfg.BatchSize)
		if err != nil {
			return fmt.Errorf("query P5 response SLA candidates: %w", err)
		}
		if len(candidates) == 0 {
			return nil
		}

		target, fallbackUsed, ok, err := resolveEscalationGroup(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			skipped = len(candidates)
			s.warnMissingGroup(ctx, "p5_response:ESCALATION_OR_ADMIN_ALERT",
				"neither ESCALATION nor ADMIN_ALERT group is configured; deferring P5 response SLA escalation",
				slog.Int("pending_reports", len(candidates)),
			)
			return nil
		}
		s.clearWarn("p5_response:ESCALATION_OR_ADMIN_ALERT")

		for _, c := range candidates {
			tag, err := tx.Exec(ctx, `
				UPDATE reports
				   SET response_escalated_at = $2
				 WHERE id = $1
				   AND response_escalated_at IS NULL
			`, c.ID, now)
			if err != nil {
				return fmt.Errorf("stamp response_escalated_at for P5 report %s: %w", c.ID, err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}

			if err := insertEscalationHistory(ctx, tx, c.ID, c.Status,
				"Eskalasi SLA respons P5 dimasukkan ke antrean notifikasi.", now); err != nil {
				return err
			}

			repID := c.ID
			chatID := target.ChatID
			groupID := target.ID
			if _, _, err := notification.EnqueueWithQuerier(ctx, tx, now, notification.EnqueueInput{
				ReportID:        &repID,
				EventType:       notification.EventSLAResponseBreach,
				Channel:         notification.ChannelTelegram,
				RecipientChatID: &chatID,
				TelegramGroupID: &groupID,
				Payload: map[string]any{
					"text": FormatP5ResponseBreachMessage(c, fallbackUsed),
				},
				DedupeKey: fmt.Sprintf("sla:response:%s:escalation", c.ID),
			}); err != nil {
				return fmt.Errorf("enqueue P5 response SLA alert for %s: %w", c.ID, err)
			}
			escalated++
		}
		return nil
	})
	return escalated, skipped, err
}

// Rule 3: P1-P4 Response SLA (DISPATCHED, P1..P4 > response_due_at) -> BOTH ADMIN_ALERT and TECHNICIAN_GROUP.
func (s *Scanner) scanStandardResponseBreaches(ctx context.Context, now time.Time) (int, int, error) {
	escalated := 0
	skipped := 0

	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		candidates, err := queryCandidates(ctx, tx, `
			SELECT r.id, r.ticket_number, r.status, r.location_category, r.priority_score,
			       r.damage_summary, r.description, r.location_note,
			       r.review_due_at, r.response_due_at, r.resolution_due_at,
			       NULL::text, NULL::bigint
			  FROM reports r
			 WHERE r.status = 'DISPATCHED'
			   AND r.priority_score BETWEEN 1 AND 4
			   AND r.response_due_at IS NOT NULL
			   AND r.response_due_at < $1
			   AND r.response_escalated_at IS NULL
			 ORDER BY r.response_due_at ASC
			 FOR UPDATE OF r SKIP LOCKED
			 LIMIT $2
		`, now, s.cfg.BatchSize)
		if err != nil {
			return fmt.Errorf("query P1-P4 response SLA candidates: %w", err)
		}
		if len(candidates) == 0 {
			return nil
		}

		adminGroup, adminOK, err := findActiveGroupByPurpose(ctx, tx, technician.GroupPurposeAdminAlert)
		if err != nil {
			return err
		}
		if !adminOK {
			skipped = len(candidates)
			s.warnMissingGroup(ctx, "std_response:ADMIN_ALERT",
				"ADMIN_ALERT group not configured; deferring P1-P4 response SLA escalation",
				slog.Int("pending_reports", len(candidates)),
			)
			return nil
		}
		s.clearWarn("std_response:ADMIN_ALERT")

		specGroups := make(map[string]targetGroup)
		for _, c := range candidates {
			if c.LocationCategory == nil || strings.TrimSpace(*c.LocationCategory) == "" {
				skipped++
				continue
			}
			cat := strings.TrimSpace(*c.LocationCategory)
			techGroup, cached := specGroups[cat]
			if !cached {
				found, ok, lookupErr := findActiveTechnicianGroup(ctx, tx, cat)
				if lookupErr != nil {
					return lookupErr
				}
				if !ok {
					skipped++
					s.warnMissingGroup(ctx, "std_response:TECH_"+cat,
						"TECHNICIAN_GROUP not configured for category; deferring P1-P4 response SLA escalation",
						slog.String("category", cat),
					)
					continue
				}
				s.clearWarn("std_response:TECH_" + cat)
				specGroups[cat] = found
				techGroup = found
			}

			tag, err := tx.Exec(ctx, `
				UPDATE reports
				   SET response_escalated_at = $2
				 WHERE id = $1
				   AND response_escalated_at IS NULL
			`, c.ID, now)
			if err != nil {
				return fmt.Errorf("stamp response_escalated_at for report %s: %w", c.ID, err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}

			if err := insertEscalationHistory(ctx, tx, c.ID, c.Status,
				"Eskalasi SLA respons dimasukkan ke antrean notifikasi.", now); err != nil {
				return err
			}

			repID := c.ID
			adminChatID := adminGroup.ChatID
			adminGroupID := adminGroup.ID
			if _, _, err := notification.EnqueueWithQuerier(ctx, tx, now, notification.EnqueueInput{
				ReportID:        &repID,
				EventType:       notification.EventSLAResponseBreach,
				Channel:         notification.ChannelTelegram,
				RecipientChatID: &adminChatID,
				TelegramGroupID: &adminGroupID,
				Payload: map[string]any{
					"text": FormatStandardResponseBreachAdminMessage(c),
				},
				DedupeKey: fmt.Sprintf("sla:response:%s:admin", c.ID),
			}); err != nil {
				return fmt.Errorf("enqueue P1-P4 response SLA admin alert for %s: %w", c.ID, err)
			}

			techChatID := techGroup.ChatID
			techGroupID := techGroup.ID
			if _, _, err := notification.EnqueueWithQuerier(ctx, tx, now, notification.EnqueueInput{
				ReportID:        &repID,
				EventType:       notification.EventSLAResponseBreach,
				Channel:         notification.ChannelTelegram,
				RecipientChatID: &techChatID,
				TelegramGroupID: &techGroupID,
				Payload: map[string]any{
					"text": FormatStandardResponseBreachGroupReminder(c),
				},
				DedupeKey: fmt.Sprintf("sla:response:%s:group", c.ID),
			}); err != nil {
				return fmt.Errorf("enqueue P1-P4 response SLA technician reminder for %s: %w", c.ID, err)
			}
			escalated++
		}
		return nil
	})
	return escalated, skipped, err
}

// Rule 4: Resolution SLA (DISPATCHED/ASSIGNED/IN_PROGRESS > resolution_due_at) -> ADMIN_ALERT + optional assignee DM.
func (s *Scanner) scanResolutionBreaches(ctx context.Context, now time.Time) (int, int, error) {
	escalated := 0
	skipped := 0

	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		candidates, err := queryCandidates(ctx, tx, `
			SELECT r.id, r.ticket_number, r.status, r.location_category, r.priority_score,
			       r.damage_summary, r.description, r.location_note,
			       r.review_due_at, r.response_due_at, r.resolution_due_at,
			       t.full_name, t.telegram_private_chat_id
			  FROM reports r
			  LEFT JOIN technicians t ON t.id = r.assigned_technician_id
			 WHERE r.status IN ('DISPATCHED', 'ASSIGNED', 'IN_PROGRESS')
			   AND r.resolution_due_at IS NOT NULL
			   AND r.resolution_due_at < $1
			   AND r.resolution_escalated_at IS NULL
			 ORDER BY r.resolution_due_at ASC
			 FOR UPDATE OF r SKIP LOCKED
			 LIMIT $2
		`, now, s.cfg.BatchSize)
		if err != nil {
			return fmt.Errorf("query resolution SLA candidates: %w", err)
		}
		if len(candidates) == 0 {
			return nil
		}

		adminGroup, ok, err := findActiveGroupByPurpose(ctx, tx, technician.GroupPurposeAdminAlert)
		if err != nil {
			return err
		}
		if !ok {
			skipped = len(candidates)
			s.warnMissingGroup(ctx, "resolution:ADMIN_ALERT",
				"ADMIN_ALERT group not configured; deferring resolution SLA escalation",
				slog.Int("pending_reports", len(candidates)),
			)
			return nil
		}
		s.clearWarn("resolution:ADMIN_ALERT")

		for _, c := range candidates {
			tag, err := tx.Exec(ctx, `
				UPDATE reports
				   SET resolution_escalated_at = $2
				 WHERE id = $1
				   AND resolution_escalated_at IS NULL
			`, c.ID, now)
			if err != nil {
				return fmt.Errorf("stamp resolution_escalated_at for report %s: %w", c.ID, err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}

			if err := insertEscalationHistory(ctx, tx, c.ID, c.Status,
				"Eskalasi SLA penyelesaian dimasukkan ke antrean notifikasi.", now); err != nil {
				return err
			}

			repID := c.ID
			adminChatID := adminGroup.ChatID
			adminGroupID := adminGroup.ID
			if _, _, err := notification.EnqueueWithQuerier(ctx, tx, now, notification.EnqueueInput{
				ReportID:        &repID,
				EventType:       notification.EventSLAResolutionBreach,
				Channel:         notification.ChannelTelegram,
				RecipientChatID: &adminChatID,
				TelegramGroupID: &adminGroupID,
				Payload: map[string]any{
					"text": FormatResolutionBreachAdminMessage(c),
				},
				DedupeKey: fmt.Sprintf("sla:resolution:%s:admin", c.ID),
			}); err != nil {
				return fmt.Errorf("enqueue resolution SLA admin alert for %s: %w", c.ID, err)
			}

			if (c.Status == report.StatusAssigned || c.Status == report.StatusInProgress) &&
				c.AssigneePrivateChatID != nil && *c.AssigneePrivateChatID != 0 {
				techChatID := *c.AssigneePrivateChatID
				if _, _, err := notification.EnqueueWithQuerier(ctx, tx, now, notification.EnqueueInput{
					ReportID:        &repID,
					EventType:       notification.EventSLAResolutionBreach,
					Channel:         notification.ChannelTelegram,
					RecipientChatID: &techChatID,
					Payload: map[string]any{
						"text": FormatResolutionBreachTechnicianDM(c),
					},
					DedupeKey: fmt.Sprintf("sla:resolution:%s:assignee", c.ID),
				}); err != nil {
					return fmt.Errorf("enqueue resolution SLA technician DM for %s: %w", c.ID, err)
				}
			}
			escalated++
		}
		return nil
	})
	return escalated, skipped, err
}

// Summary computes 24/7 calendar SLA compliance metrics overall and per priority (P5..P1)
// optionally bounded by [from, to] on reports.created_at.
func (s *Scanner) Summary(ctx context.Context, from, to *time.Time) (Summary, error) {
	now := s.clk.Now()
	out := Summary{
		EvaluatedAt: now,
		From:        from,
		To:          to,
		ByPriority:  make([]PrioritySummary, 0, 5),
	}

	err := s.db.Pool().QueryRow(ctx, `
		SELECT
			count(*),
			count(*) FILTER (WHERE status IN ('SUBMITTED','NEEDS_REVIEW','DISPATCHED','ASSIGNED','IN_PROGRESS')),
			count(*) FILTER (WHERE status = 'COMPLETED'),
			count(*) FILTER (WHERE status = 'NEEDS_REVIEW'),
			count(*) FILTER (WHERE status = 'REJECTED'),
			count(*) FILTER (WHERE status = 'NEEDS_REVIEW' AND review_due_at IS NOT NULL AND review_due_at < $1),
			count(*) FILTER (
				WHERE (status = 'NEEDS_REVIEW' AND review_due_at IS NOT NULL AND review_due_at < $1)
				   OR (status = 'DISPATCHED' AND response_due_at IS NOT NULL AND response_due_at < $1)
				   OR (status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS') AND resolution_due_at IS NOT NULL AND resolution_due_at < $1)
			),
			count(*) FILTER (WHERE response_due_at IS NOT NULL AND assigned_at IS NOT NULL AND assigned_at <= response_due_at),
			count(*) FILTER (
				WHERE response_due_at IS NOT NULL AND (
					(assigned_at IS NOT NULL AND assigned_at > response_due_at)
					OR (assigned_at IS NULL AND status = 'DISPATCHED' AND response_due_at < $1)
				)
			),
			count(*) FILTER (WHERE resolution_due_at IS NOT NULL AND completed_at IS NOT NULL AND completed_at <= resolution_due_at),
			count(*) FILTER (
				WHERE resolution_due_at IS NOT NULL AND (
					(completed_at IS NOT NULL AND completed_at > resolution_due_at)
					OR (completed_at IS NULL AND status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS') AND resolution_due_at < $1)
				)
			)
		FROM reports
		WHERE ($2::timestamptz IS NULL OR created_at >= $2)
		  AND ($3::timestamptz IS NULL OR created_at <= $3)
	`, now, from, to).Scan(
		&out.TotalReports,
		&out.OpenReports,
		&out.CompletedReports,
		&out.NeedsReviewReports,
		&out.RejectedReports,
		&out.ReviewBreached,
		&out.ActiveBreachedReports,
		&out.ResponseMet,
		&out.ResponseBreached,
		&out.ResolutionMet,
		&out.ResolutionBreached,
	)
	if err != nil {
		return Summary{}, fmt.Errorf("query overall SLA summary: %w", err)
	}
	out.ResponseCompliancePct = compliancePct(out.ResponseMet, out.ResponseBreached)
	out.ResolutionCompliancePct = compliancePct(out.ResolutionMet, out.ResolutionBreached)

	rows, err := s.db.Pool().Query(ctx, `
		SELECT
			priority_score,
			count(*),
			count(*) FILTER (WHERE status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS')),
			count(*) FILTER (WHERE status = 'COMPLETED'),
			count(*) FILTER (WHERE response_due_at IS NOT NULL AND assigned_at IS NOT NULL AND assigned_at <= response_due_at),
			count(*) FILTER (
				WHERE response_due_at IS NOT NULL AND (
					(assigned_at IS NOT NULL AND assigned_at > response_due_at)
					OR (assigned_at IS NULL AND status = 'DISPATCHED' AND response_due_at < $1)
				)
			),
			count(*) FILTER (WHERE resolution_due_at IS NOT NULL AND completed_at IS NOT NULL AND completed_at <= resolution_due_at),
			count(*) FILTER (
				WHERE resolution_due_at IS NOT NULL AND (
					(completed_at IS NOT NULL AND completed_at > resolution_due_at)
					OR (completed_at IS NULL AND status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS') AND resolution_due_at < $1)
				)
			)
		FROM reports
		WHERE priority_score IS NOT NULL
		  AND ($2::timestamptz IS NULL OR created_at >= $2)
		  AND ($3::timestamptz IS NULL OR created_at <= $3)
		GROUP BY priority_score
	`, now, from, to)
	if err != nil {
		return Summary{}, fmt.Errorf("query priority SLA summary: %w", err)
	}
	defer rows.Close()

	byScore := make(map[int]PrioritySummary, 5)
	for rows.Next() {
		var ps PrioritySummary
		if scanErr := rows.Scan(
			&ps.PriorityScore,
			&ps.TotalReports,
			&ps.OpenReports,
			&ps.CompletedReports,
			&ps.ResponseMet,
			&ps.ResponseBreached,
			&ps.ResolutionMet,
			&ps.ResolutionBreached,
		); scanErr != nil {
			return Summary{}, fmt.Errorf("scan priority SLA summary: %w", scanErr)
		}
		ps.ResponseCompliancePct = compliancePct(ps.ResponseMet, ps.ResponseBreached)
		ps.ResolutionCompliancePct = compliancePct(ps.ResolutionMet, ps.ResolutionBreached)
		byScore[ps.PriorityScore] = ps
	}
	if err := rows.Err(); err != nil {
		return Summary{}, fmt.Errorf("iterate priority SLA summary: %w", err)
	}

	for score := 5; score >= 1; score-- {
		if ps, exists := byScore[score]; exists {
			out.ByPriority = append(out.ByPriority, ps)
		} else {
			out.ByPriority = append(out.ByPriority, PrioritySummary{PriorityScore: score})
		}
	}

	return out, nil
}

func compliancePct(met, breached int) *float64 {
	total := met + breached
	if total <= 0 {
		return nil
	}
	pct := math.Round((float64(met)*100.0/float64(total))*10.0) / 10.0
	return &pct
}

func (s *Scanner) warnMissingGroup(ctx context.Context, key, msg string, attrs ...any) {
	if s.logger == nil {
		return
	}
	if !s.shouldWarn(key) {
		return
	}
	args := make([]any, 0, len(attrs)+1)
	args = append(args, slog.String("missing_target_key", key))
	args = append(args, attrs...)
	s.logger.WarnContext(ctx, msg, args...)
}

func (s *Scanner) shouldWarn(key string) bool {
	now := s.clk.Now()
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	if prev, ok := s.lastWarn[key]; ok && now.Sub(prev) < s.cfg.WarnCooldown {
		return false
	}
	s.lastWarn[key] = now
	return true
}

func (s *Scanner) clearWarn(key string) {
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	delete(s.lastWarn, key)
}

func queryCandidates(ctx context.Context, q database.Querier, sql string, args ...any) ([]breachCandidate, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []breachCandidate
	for rows.Next() {
		var c breachCandidate
		if scanErr := rows.Scan(
			&c.ID,
			&c.TicketNumber,
			&c.Status,
			&c.LocationCategory,
			&c.PriorityScore,
			&c.DamageSummary,
			&c.Description,
			&c.LocationNote,
			&c.ReviewDueAt,
			&c.ResponseDueAt,
			&c.ResolutionDueAt,
			&c.AssigneeName,
			&c.AssigneePrivateChatID,
		); scanErr != nil {
			return nil, scanErr
		}
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

func findActiveGroupByPurpose(ctx context.Context, q database.Querier, purpose string) (targetGroup, bool, error) {
	var g targetGroup
	err := q.QueryRow(ctx, `
		SELECT id, chat_id, title, purpose
		  FROM telegram_groups
		 WHERE purpose = $1
		   AND is_active = true
		 LIMIT 1
	`, purpose).Scan(&g.ID, &g.ChatID, &g.Title, &g.Purpose)
	if err != nil {
		if database.IsNotFound(err) {
			return targetGroup{}, false, nil
		}
		return targetGroup{}, false, fmt.Errorf("lookup active telegram group %s: %w", purpose, err)
	}
	return g, true, nil
}

func findActiveTechnicianGroup(ctx context.Context, q database.Querier, specialization string) (targetGroup, bool, error) {
	var g targetGroup
	err := q.QueryRow(ctx, `
		SELECT id, chat_id, title, purpose
		  FROM telegram_groups
		 WHERE purpose = 'TECHNICIAN_GROUP'
		   AND specialization = $1
		   AND is_active = true
		 LIMIT 1
	`, specialization).Scan(&g.ID, &g.ChatID, &g.Title, &g.Purpose)
	if err != nil {
		if database.IsNotFound(err) {
			return targetGroup{}, false, nil
		}
		return targetGroup{}, false, fmt.Errorf("lookup active technician group %s: %w", specialization, err)
	}
	return g, true, nil
}

// resolveEscalationGroup implements [D-18]: use active ESCALATION group, falling back to ADMIN_ALERT.
func resolveEscalationGroup(ctx context.Context, q database.Querier) (targetGroup, bool, bool, error) {
	if g, ok, err := findActiveGroupByPurpose(ctx, q, technician.GroupPurposeEscalation); err != nil {
		return targetGroup{}, false, false, err
	} else if ok {
		return g, false, true, nil
	}
	if g, ok, err := findActiveGroupByPurpose(ctx, q, technician.GroupPurposeAdminAlert); err != nil {
		return targetGroup{}, false, false, err
	} else if ok {
		return g, true, true, nil
	}
	return targetGroup{}, false, false, nil
}

func insertEscalationHistory(ctx context.Context, q database.Querier, reportID, status, note string, now time.Time) error {
	_, err := q.Exec(ctx, `
		INSERT INTO report_status_history (report_id, from_status, to_status, actor_type, note, created_at)
		VALUES ($1, $2, $3, 'SYSTEM', $4, $5)
	`, reportID, status, status, note, now)
	if err != nil {
		return fmt.Errorf("insert SLA escalation history for %s: %w", reportID, err)
	}
	return nil
}

// FormatManualReviewBreachMessage builds a PII-free Telegram alert for Manual Review SLA breach.
func FormatManualReviewBreachMessage(c breachCandidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[ESKALASI SLA TINJAUAN MANUAL] %s\n", c.ticketCode())
	fmt.Fprintf(&b, "Status     : Perlu Tinjauan Admin (NEEDS_REVIEW)\n")
	fmt.Fprintf(&b, "Ringkasan  : %s\n", c.summaryText())
	fmt.Fprintf(&b, "Lokasi     : %s\n", c.locationText())
	fmt.Fprintf(&b, "Batas SLA  : %s\n", formatWIB(c.ReviewDueAt))
	fmt.Fprintf(&b, "Tindakan   : Mohon Admin segera menetapkan kategori dan prioritas laporan di Dashboard Admin.")
	return b.String()
}

// FormatP5ResponseBreachMessage builds a PII-free Telegram alert for P5 Response SLA breach.
func FormatP5ResponseBreachMessage(c breachCandidate, fallbackToAdmin bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[ESKALASI KRITIS P5 - SLA RESPONS TERLEWAT] %s\n", c.ticketCode())
	fmt.Fprintf(&b, "Prioritas  : %s\n", priorityLabel(c.PriorityScore))
	fmt.Fprintf(&b, "Kategori   : %s\n", categoryLabel(c.LocationCategory))
	fmt.Fprintf(&b, "Ringkasan  : %s\n", c.summaryText())
	fmt.Fprintf(&b, "Lokasi     : %s\n", c.locationText())
	fmt.Fprintf(&b, "Batas SLA  : %s\n", formatWIB(c.ResponseDueAt))
	if fallbackToAdmin {
		fmt.Fprintf(&b, "Catatan    : Dikirim ke grup ADMIN_ALERT (grup ESCALATION belum terdaftar).\n")
	}
	fmt.Fprintf(&b, "Tindakan   : Laporan kritis belum diambil teknisi melewati batas respons 15 menit. Mohon koordinasi segera.")
	return b.String()
}

// FormatStandardResponseBreachAdminMessage builds a PII-free ADMIN_ALERT message for P1-P4 Response SLA breach.
func FormatStandardResponseBreachAdminMessage(c breachCandidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[ESKALASI SLA RESPONS] %s\n", c.ticketCode())
	fmt.Fprintf(&b, "Prioritas  : %s\n", priorityLabel(c.PriorityScore))
	fmt.Fprintf(&b, "Kategori   : %s\n", categoryLabel(c.LocationCategory))
	fmt.Fprintf(&b, "Ringkasan  : %s\n", c.summaryText())
	fmt.Fprintf(&b, "Lokasi     : %s\n", c.locationText())
	fmt.Fprintf(&b, "Batas SLA  : %s\n", formatWIB(c.ResponseDueAt))
	fmt.Fprintf(&b, "Tindakan   : Laporan berstatus DISPATCHED belum diambil teknisi hingga melewati target respons.")
	return b.String()
}

// FormatStandardResponseBreachGroupReminder builds a PII-free reminder for the technician group on P1-P4 Response SLA breach.
func FormatStandardResponseBreachGroupReminder(c breachCandidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[PENGINGAT SLA RESPONS] %s\n", c.ticketCode())
	fmt.Fprintf(&b, "Prioritas  : %s\n", priorityLabel(c.PriorityScore))
	fmt.Fprintf(&b, "Kategori   : %s\n", categoryLabel(c.LocationCategory))
	fmt.Fprintf(&b, "Ringkasan  : %s\n", c.summaryText())
	fmt.Fprintf(&b, "Lokasi     : %s\n", c.locationText())
	fmt.Fprintf(&b, "Batas SLA  : %s\n", formatWIB(c.ResponseDueAt))
	fmt.Fprintf(&b, "Tindakan   : Target waktu respons telah terlewat. Mohon teknisi yang tersedia segera mengambil tugas ini.")
	return b.String()
}

// FormatResolutionBreachAdminMessage builds a PII-free ADMIN_ALERT message for Resolution SLA breach.
func FormatResolutionBreachAdminMessage(c breachCandidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[ESKALASI SLA PENYELESAIAN] %s\n", c.ticketCode())
	fmt.Fprintf(&b, "Status     : %s\n", c.Status)
	fmt.Fprintf(&b, "Prioritas  : %s\n", priorityLabel(c.PriorityScore))
	fmt.Fprintf(&b, "Kategori   : %s\n", categoryLabel(c.LocationCategory))
	fmt.Fprintf(&b, "Ringkasan  : %s\n", c.summaryText())
	fmt.Fprintf(&b, "Lokasi     : %s\n", c.locationText())
	if c.AssigneeName != nil && strings.TrimSpace(*c.AssigneeName) != "" {
		fmt.Fprintf(&b, "Teknisi    : %s\n", strings.TrimSpace(*c.AssigneeName))
	} else {
		fmt.Fprintf(&b, "Teknisi    : Belum diambil teknisi\n")
	}
	fmt.Fprintf(&b, "Batas SLA  : %s\n", formatWIB(c.ResolutionDueAt))
	fmt.Fprintf(&b, "Tindakan   : Target waktu penyelesaian laporan telah terlewat. Mohon tindak lanjut Admin.")
	return b.String()
}

// FormatResolutionBreachTechnicianDM builds a PII-free DM reminder to the assigned technician.
func FormatResolutionBreachTechnicianDM(c breachCandidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[PENGINGAT SLA PENYELESAIAN] %s\n", c.ticketCode())
	fmt.Fprintf(&b, "Status     : %s\n", c.Status)
	fmt.Fprintf(&b, "Prioritas  : %s\n", priorityLabel(c.PriorityScore))
	fmt.Fprintf(&b, "Ringkasan  : %s\n", c.summaryText())
	fmt.Fprintf(&b, "Lokasi     : %s\n", c.locationText())
	fmt.Fprintf(&b, "Batas SLA  : %s\n", formatWIB(c.ResolutionDueAt))
	fmt.Fprintf(&b, "Tindakan   : Batas waktu penyelesaian tugas Anda telah terlewat. Mohon segera perbarui progres atau kirim foto After.")
	return b.String()
}

func categoryLabel(cat *string) string {
	if cat == nil {
		return "-"
	}
	switch strings.TrimSpace(*cat) {
	case report.CategoryClassroom:
		return "Ruang Kelas"
	case report.CategoryPublicInfrastructure:
		return "Infrastruktur Umum"
	default:
		return "-"
	}
}

func priorityLabel(score *int) string {
	if score == nil {
		return "-"
	}
	switch *score {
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
