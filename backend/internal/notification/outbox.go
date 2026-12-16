package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"ilapor/backend/internal/jobs"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
)

// Notification channels persisted in notifications.channel.
const (
	ChannelTelegram = "TELEGRAM"
	ChannelInApp    = "IN_APP"
)

// Notification delivery statuses persisted in notifications.status.
const (
	StatusPending = "PENDING"
	StatusSending = "SENDING"
	StatusSent    = "SENT"
	StatusFailed  = "FAILED"
)

// Notification event types persisted in notifications.event_type.
const (
	EventReportCreated         = "REPORT_CREATED"
	EventReportDispatched      = "REPORT_DISPATCHED"
	EventReportClaimed         = "REPORT_CLAIMED"
	EventStatusChanged         = "STATUS_CHANGED"
	EventReportCompleted       = "REPORT_COMPLETED"
	EventAIFailed              = "AI_FAILED"
	EventCriticalReport        = "CRITICAL_REPORT"
	EventManualReviewSLABreach = "MANUAL_REVIEW_SLA_BREACH"
	EventSLAResponseBreach     = "SLA_RESPONSE_BREACH"
	EventSLAResolutionBreach   = "SLA_RESOLUTION_BREACH"
)

var (
	// ErrNoNotificationAvailable indicates no PENDING notification is ready to claim.
	ErrNoNotificationAvailable = errors.New("no ready notification available")

	// ErrLeaseLost indicates the worker lost its lease on a SENDING notification.
	ErrLeaseLost = errors.New("notification lease lost")

	// ErrNotificationNotFound indicates the target notification does not exist or belongs to another user.
	ErrNotificationNotFound = errors.New("notification not found")
)

// Notification represents a row in the PostgreSQL notifications outbox table.
type Notification struct {
	ID                string          `json:"id"`
	ReportID          *string         `json:"report_id,omitempty"`
	EventType         string          `json:"event_type"`
	Channel           string          `json:"channel"`
	RecipientChatID   *int64          `json:"recipient_chat_id,omitempty"`
	RecipientUserID   *string         `json:"recipient_user_id,omitempty"`
	TelegramGroupID   *string         `json:"telegram_group_id,omitempty"`
	Payload           json.RawMessage `json:"payload"`
	DedupeKey         string          `json:"dedupe_key"`
	Status            string          `json:"status"`
	Attempts          int             `json:"attempts"`
	MaxAttempts       int             `json:"max_attempts"`
	NextAttemptAt     time.Time       `json:"next_attempt_at"`
	LockedBy          *string         `json:"locked_by,omitempty"`
	LeaseExpiresAt    *time.Time      `json:"lease_expires_at,omitempty"`
	LastError         *string         `json:"last_error,omitempty"`
	SentAt            *time.Time      `json:"sent_at,omitempty"`
	TelegramMessageID *int64          `json:"telegram_message_id,omitempty"`
	ReadAt            *time.Time      `json:"read_at,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
}

// EnqueueInput describes an outbox notification to insert idempotently by DedupeKey.
type EnqueueInput struct {
	ReportID        *string
	EventType       string
	Channel         string
	RecipientChatID *int64
	RecipientUserID *string
	TelegramGroupID *string
	Payload         any
	DedupeKey       string
	MaxAttempts     int
	NextAttemptAt   time.Time
}

// Store defines the persistence contract for the transactional notification outbox and in-app inbox.
type Store interface {
	Enqueue(ctx context.Context, in EnqueueInput) (created bool, n Notification, err error)
	EnqueueInApp(ctx context.Context, in EnqueueInput) (created bool, n Notification, err error)
	ClaimNext(ctx context.Context, channel, workerID string, lease time.Duration) (Notification, error)
	MarkSent(ctx context.Context, id, workerID string, telegramMessageID *int64) error
	FailOrRetry(ctx context.Context, id, workerID string, permanent bool, errMsg string, retryAfter, retryBase, retryMax time.Duration) (exhausted bool, updated Notification, err error)
	ReapStuck(ctx context.Context, limit int, retryBase, retryMax time.Duration) (int, error)
	ListSentTelegramByReport(ctx context.Context, reportID string) ([]Notification, error)
	ListInAppByUser(ctx context.Context, userID string, unreadOnly bool, page, pageSize int) (items []Notification, total int, unreadCount int, err error)
	MarkInAppRead(ctx context.Context, id, userID string) (Notification, error)
}

// Repository implements Store against PostgreSQL using FOR UPDATE SKIP LOCKED and lease fencing.
type Repository struct {
	db  *database.DB
	clk clock.Clock
}

// NewRepository constructs a PostgreSQL-backed notification outbox repository.
func NewRepository(db *database.DB, clk clock.Clock) *Repository {
	if clk == nil {
		clk = clock.RealClock{}
	}
	return &Repository{db: db, clk: clk}
}

const selectNotificationCols = `
	id, report_id, event_type, channel, recipient_chat_id, recipient_user_id,
	telegram_group_id, payload, dedupe_key, status, attempts, max_attempts,
	next_attempt_at, locked_by, lease_expires_at, last_error, sent_at,
	telegram_message_id, read_at, created_at
`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanNotification(row rowScanner) (Notification, error) {
	var n Notification
	err := row.Scan(
		&n.ID, &n.ReportID, &n.EventType, &n.Channel, &n.RecipientChatID, &n.RecipientUserID,
		&n.TelegramGroupID, &n.Payload, &n.DedupeKey, &n.Status, &n.Attempts, &n.MaxAttempts,
		&n.NextAttemptAt, &n.LockedBy, &n.LeaseExpiresAt, &n.LastError, &n.SentAt,
		&n.TelegramMessageID, &n.ReadAt, &n.CreatedAt,
	)
	return n, err
}

// EnqueueWithQuerier inserts a PENDING (or SENT for IN_APP) notification idempotently using q
// so callers such as the SLA scanner can enqueue atomically inside an existing pgx.Tx.
func EnqueueWithQuerier(ctx context.Context, q database.Querier, now time.Time, in EnqueueInput) (bool, Notification, error) {
	dedupeKey := strings.TrimSpace(in.DedupeKey)
	if dedupeKey == "" {
		return false, Notification{}, errors.New("dedupe_key is required for notification enqueue")
	}
	channel := strings.TrimSpace(in.Channel)
	if channel == "" {
		channel = ChannelTelegram
	}
	eventType := strings.TrimSpace(in.EventType)
	if eventType == "" {
		eventType = EventReportDispatched
	}
	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	nextAttempt := in.NextAttemptAt
	if nextAttempt.IsZero() {
		nextAttempt = now
	}

	initialStatus := StatusPending
	var sentAt *time.Time
	if channel == ChannelInApp {
		initialStatus = StatusSent
		t := now
		sentAt = &t
	}

	var payloadBytes []byte
	switch p := in.Payload.(type) {
	case []byte:
		payloadBytes = p
	case json.RawMessage:
		payloadBytes = p
	default:
		b, err := json.Marshal(in.Payload)
		if err != nil {
			return false, Notification{}, fmt.Errorf("marshal notification payload: %w", err)
		}
		payloadBytes = b
	}

	n, err := scanNotification(q.QueryRow(ctx, `
		INSERT INTO notifications (
			report_id, event_type, channel, recipient_chat_id, recipient_user_id,
			telegram_group_id, payload, dedupe_key, status, attempts, max_attempts,
			next_attempt_at, sent_at, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, $10, $11, $12, $13)
		ON CONFLICT (dedupe_key) DO NOTHING
		RETURNING `+selectNotificationCols,
		in.ReportID, eventType, channel, in.RecipientChatID, in.RecipientUserID,
		in.TelegramGroupID, payloadBytes, dedupeKey, initialStatus, maxAttempts, nextAttempt, sentAt, now,
	))
	if err != nil {
		if database.IsNotFound(err) {
			existing, getErr := scanNotification(q.QueryRow(ctx, `
				SELECT `+selectNotificationCols+` FROM notifications WHERE dedupe_key = $1
			`, dedupeKey))
			if getErr != nil {
				return false, Notification{}, fmt.Errorf("fetch deduplicated notification: %w", getErr)
			}
			return false, existing, nil
		}
		return false, Notification{}, fmt.Errorf("enqueue notification: %w", err)
	}
	return true, n, nil
}

// Enqueue inserts a PENDING notification idempotently using ON CONFLICT (dedupe_key) DO NOTHING.
func (r *Repository) Enqueue(ctx context.Context, in EnqueueInput) (bool, Notification, error) {
	return EnqueueWithQuerier(ctx, r.db.Pool(), r.clk.Now(), in)
}

// EnqueueInApp inserts an immediately readable IN_APP notification scoped to in.RecipientUserID.
func (r *Repository) EnqueueInApp(ctx context.Context, in EnqueueInput) (bool, Notification, error) {
	if in.RecipientUserID == nil || strings.TrimSpace(*in.RecipientUserID) == "" {
		return false, Notification{}, errors.New("recipient_user_id is required for IN_APP notification")
	}
	in.Channel = ChannelInApp
	return EnqueueWithQuerier(ctx, r.db.Pool(), r.clk.Now(), in)
}

// ClaimNext atomically claims one ready PENDING notification for channel using FOR UPDATE SKIP LOCKED.
func (r *Repository) ClaimNext(ctx context.Context, channel, workerID string, lease time.Duration) (Notification, error) {
	if strings.TrimSpace(workerID) == "" {
		return Notification{}, errors.New("workerID is required to claim notification")
	}
	if strings.TrimSpace(channel) == "" {
		channel = ChannelTelegram
	}
	if lease <= 0 {
		lease = 60 * time.Second
	}
	now := r.clk.Now()
	leaseExpiresAt := now.Add(lease)

	n, err := scanNotification(r.db.Pool().QueryRow(ctx, `
		UPDATE notifications
		   SET status = 'SENDING',
		       locked_by = $1,
		       lease_expires_at = $3,
		       attempts = attempts + 1
		 WHERE id = (
		     SELECT id
		       FROM notifications
		      WHERE status = 'PENDING'
		        AND channel = $4
		        AND next_attempt_at <= $2
		      ORDER BY next_attempt_at ASC, created_at ASC
		      FOR UPDATE SKIP LOCKED
		      LIMIT 1
		 )
		RETURNING `+selectNotificationCols,
		strings.TrimSpace(workerID), now, leaseExpiresAt, strings.TrimSpace(channel),
	))
	if err != nil {
		if database.IsNotFound(err) {
			return Notification{}, ErrNoNotificationAvailable
		}
		return Notification{}, fmt.Errorf("claim next notification: %w", err)
	}
	return n, nil
}

// MarkSent transitions a SENDING notification owned by workerID to SENT and records telegram_message_id.
func (r *Repository) MarkSent(ctx context.Context, id, workerID string, telegramMessageID *int64) error {
	now := r.clk.Now()
	tag, err := r.db.Pool().Exec(ctx, `
		UPDATE notifications
		   SET status = 'SENT',
		       sent_at = $3,
		       telegram_message_id = $4,
		       locked_by = NULL,
		       lease_expires_at = NULL,
		       last_error = NULL
		 WHERE id = $1
		   AND status = 'SENDING'
		   AND locked_by = $2
	`, strings.TrimSpace(id), strings.TrimSpace(workerID), now, telegramMessageID)
	if err != nil {
		return fmt.Errorf("mark notification sent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrLeaseLost
	}
	return nil
}

// FailOrRetry transitions a SENDING notification either back to PENDING with exponential backoff
// (respecting retryAfter when larger) or to FAILED when permanent or attempts >= max_attempts.
func (r *Repository) FailOrRetry(
	ctx context.Context,
	id, workerID string,
	permanent bool,
	errMsg string,
	retryAfter, retryBase, retryMax time.Duration,
) (bool, Notification, error) {
	now := r.clk.Now()
	safeErr := jobs.SanitizeErrorMessage(errMsg)

	var attempts, maxAttempts int
	err := r.db.Pool().QueryRow(ctx, `
		SELECT attempts, max_attempts
		  FROM notifications
		 WHERE id = $1
		   AND status = 'SENDING'
		   AND locked_by = $2
		   FOR UPDATE
	`, strings.TrimSpace(id), strings.TrimSpace(workerID)).Scan(&attempts, &maxAttempts)
	if err != nil {
		if database.IsNotFound(err) {
			return false, Notification{}, ErrLeaseLost
		}
		return false, Notification{}, fmt.Errorf("inspect notification for fail/retry: %w", err)
	}

	exhausted := permanent || attempts >= maxAttempts
	if exhausted {
		updated, upErr := scanNotification(r.db.Pool().QueryRow(ctx, `
			UPDATE notifications
			   SET status = 'FAILED',
			       locked_by = NULL,
			       lease_expires_at = NULL,
			       last_error = $3
			 WHERE id = $1
			   AND status = 'SENDING'
			   AND locked_by = $2
			RETURNING `+selectNotificationCols,
			strings.TrimSpace(id), strings.TrimSpace(workerID), safeErr,
		))
		if upErr != nil {
			if database.IsNotFound(upErr) {
				return false, Notification{}, ErrLeaseLost
			}
			return false, Notification{}, fmt.Errorf("mark notification failed: %w", upErr)
		}
		return true, updated, nil
	}

	backoff := jobs.ComputeBackoff(attempts, retryBase, retryMax)
	if retryAfter > backoff {
		backoff = retryAfter
	}
	nextAttempt := now.Add(backoff)
	updated, upErr := scanNotification(r.db.Pool().QueryRow(ctx, `
		UPDATE notifications
		   SET status = 'PENDING',
		       locked_by = NULL,
		       lease_expires_at = NULL,
		       next_attempt_at = $3,
		       last_error = $4
		 WHERE id = $1
		   AND status = 'SENDING'
		   AND locked_by = $2
		RETURNING `+selectNotificationCols,
		strings.TrimSpace(id), strings.TrimSpace(workerID), nextAttempt, safeErr,
	))
	if upErr != nil {
		if database.IsNotFound(upErr) {
			return false, Notification{}, ErrLeaseLost
		}
		return false, Notification{}, fmt.Errorf("requeue notification: %w", upErr)
	}
	return false, updated, nil
}

// ReapStuck recovers SENDING notifications whose lease_expires_at < now.
func (r *Repository) ReapStuck(ctx context.Context, limit int, retryBase, retryMax time.Duration) (int, error) {
	if limit <= 0 {
		limit = 20
	}
	now := r.clk.Now()

	tx, err := r.db.Pool().Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin reap stuck notifications tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT `+selectNotificationCols+`
		  FROM notifications
		 WHERE status = 'SENDING'
		   AND lease_expires_at < $1
		 ORDER BY lease_expires_at ASC
		 FOR UPDATE SKIP LOCKED
		 LIMIT $2
	`, now, limit)
	if err != nil {
		return 0, fmt.Errorf("select stuck notifications: %w", err)
	}

	var stuck []Notification
	for rows.Next() {
		n, scanErr := scanNotification(rows)
		if scanErr != nil {
			rows.Close()
			return 0, fmt.Errorf("scan stuck notification: %w", scanErr)
		}
		stuck = append(stuck, n)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate stuck notifications: %w", err)
	}
	rows.Close()

	for _, n := range stuck {
		const leaseMsg = "notification lease expired"
		if n.Attempts >= n.MaxAttempts {
			if _, upErr := tx.Exec(ctx, `
				UPDATE notifications
				   SET status = 'FAILED',
				       locked_by = NULL,
				       lease_expires_at = NULL,
				       last_error = $2
				 WHERE id = $1
			`, n.ID, leaseMsg); upErr != nil {
				return 0, fmt.Errorf("fail stuck notification %s: %w", n.ID, upErr)
			}
			continue
		}
		backoff := jobs.ComputeBackoff(n.Attempts, retryBase, retryMax)
		if _, upErr := tx.Exec(ctx, `
			UPDATE notifications
			   SET status = 'PENDING',
			       locked_by = NULL,
			       lease_expires_at = NULL,
			       next_attempt_at = $2,
			       last_error = $3
			 WHERE id = $1
		`, n.ID, now.Add(backoff), leaseMsg); upErr != nil {
			return 0, fmt.Errorf("requeue stuck notification %s: %w", n.ID, upErr)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit reap stuck notifications tx: %w", err)
	}
	return len(stuck), nil
}

// ListSentTelegramByReport returns SENT Telegram outbox entries for reportID that recorded a telegram_message_id.
func (r *Repository) ListSentTelegramByReport(ctx context.Context, reportID string) ([]Notification, error) {
	rows, err := r.db.Pool().Query(ctx, `
		SELECT `+selectNotificationCols+`
		  FROM notifications
		 WHERE report_id = $1
		   AND channel = 'TELEGRAM'
		   AND status = 'SENT'
		   AND telegram_message_id IS NOT NULL
		 ORDER BY created_at DESC
	`, strings.TrimSpace(reportID))
	if err != nil {
		return nil, fmt.Errorf("list sent telegram notifications by report: %w", err)
	}
	defer rows.Close()

	list := make([]Notification, 0)
	for rows.Next() {
		n, scanErr := scanNotification(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan sent telegram notification: %w", scanErr)
		}
		list = append(list, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sent telegram notifications: %w", err)
	}
	return list, nil
}

// ListInAppByUser returns paginated IN_APP notifications strictly owned by userID plus total and unread counts.
func (r *Repository) ListInAppByUser(ctx context.Context, userID string, unreadOnly bool, page, pageSize int) ([]Notification, int, int, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return []Notification{}, 0, 0, nil
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	var total, unreadCount int
	err := r.db.Pool().QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE NOT $2 OR read_at IS NULL),
		       count(*) FILTER (WHERE read_at IS NULL)
		  FROM notifications
		 WHERE channel = 'IN_APP'
		   AND recipient_user_id = $1
	`, uid, unreadOnly).Scan(&total, &unreadCount)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("count in-app notifications: %w", err)
	}

	offset := (page - 1) * pageSize
	rows, err := r.db.Pool().Query(ctx, `
		SELECT `+selectNotificationCols+`
		  FROM notifications
		 WHERE channel = 'IN_APP'
		   AND recipient_user_id = $1
		   AND (NOT $2 OR read_at IS NULL)
		 ORDER BY created_at DESC
		 LIMIT $3 OFFSET $4
	`, uid, unreadOnly, pageSize, offset)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list in-app notifications: %w", err)
	}
	defer rows.Close()

	list := make([]Notification, 0)
	for rows.Next() {
		n, scanErr := scanNotification(rows)
		if scanErr != nil {
			return nil, 0, 0, fmt.Errorf("scan in-app notification: %w", scanErr)
		}
		list = append(list, n)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, fmt.Errorf("iterate in-app notifications: %w", err)
	}
	return list, total, unreadCount, nil
}

// MarkInAppRead marks an IN_APP notification as read ONLY if it belongs to userID.
// Returns ErrNotificationNotFound when the row does not exist or belongs to another user.
func (r *Repository) MarkInAppRead(ctx context.Context, id, userID string) (Notification, error) {
	now := r.clk.Now()
	n, err := scanNotification(r.db.Pool().QueryRow(ctx, `
		UPDATE notifications
		   SET read_at = COALESCE(read_at, $3)
		 WHERE id = $1
		   AND channel = 'IN_APP'
		   AND recipient_user_id = $2
		RETURNING `+selectNotificationCols,
		strings.TrimSpace(id), strings.TrimSpace(userID), now,
	))
	if err != nil {
		if database.IsNotFound(err) {
			return Notification{}, ErrNotificationNotFound
		}
		return Notification{}, fmt.Errorf("mark in-app notification read: %w", err)
	}
	return n, nil
}

// Sender delivers a single claimed outbox notification to an external channel (Telegram).
type Sender interface {
	Send(ctx context.Context, n Notification) (telegramMessageID int64, retryAfter time.Duration, permanent bool, err error)
}

// RunnerConfig controls timing and retry policy for the outbox delivery loop.
type RunnerConfig struct {
	WorkerID       string
	PollInterval   time.Duration
	ReaperInterval time.Duration
	Lease          time.Duration
	SendTimeout    time.Duration
	RetryBase      time.Duration
	RetryMax       time.Duration
}

// Runner polls the notifications outbox and delivers TELEGRAM messages asynchronously.
// Delivery failures only retry or mark the outbox row FAILED and never alter reports.status.
type Runner struct {
	store  Store
	sender Sender
	logger *slog.Logger
	cfg    RunnerConfig
}

// NewRunner constructs a Telegram outbox delivery runner.
func NewRunner(store Store, sender Sender, logger *slog.Logger, cfg RunnerConfig) *Runner {
	if strings.TrimSpace(cfg.WorkerID) == "" {
		cfg.WorkerID = jobs.NewWorkerID()
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 2 * time.Second
	}
	if cfg.ReaperInterval <= 0 {
		cfg.ReaperInterval = 30 * time.Second
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 90 * time.Second
	}
	if cfg.SendTimeout <= 0 {
		cfg.SendTimeout = 45 * time.Second
	}
	if cfg.RetryBase <= 0 {
		cfg.RetryBase = 5 * time.Second
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 120 * time.Second
	}
	return &Runner{
		store:  store,
		sender: sender,
		logger: logger,
		cfg:    cfg,
	}
}

// ProcessNext claims and sends at most one ready TELEGRAM notification.
func (r *Runner) ProcessNext(ctx context.Context) (processed bool, err error) {
	n, claimErr := r.store.ClaimNext(ctx, ChannelTelegram, r.cfg.WorkerID, r.cfg.Lease)
	if claimErr != nil {
		if errors.Is(claimErr, ErrNoNotificationAvailable) {
			return false, nil
		}
		return false, claimErr
	}

	defer func() {
		if rec := recover(); rec != nil {
			if r.logger != nil {
				r.logger.ErrorContext(ctx, "recovered panic in outbox sender",
					slog.String("notification_id", n.ID),
					slog.Any("panic", rec),
				)
			}
			_, _, _ = r.store.FailOrRetry(context.Background(), n.ID, r.cfg.WorkerID, false, "sender panic recovered", 0, r.cfg.RetryBase, r.cfg.RetryMax)
			processed = true
			err = nil
		}
	}()

	sendCtx, cancel := context.WithTimeout(ctx, r.cfg.SendTimeout)
	msgID, retryAfter, permanent, sendErr := r.sender.Send(sendCtx, n)
	cancel()

	if sendErr != nil {
		safeErr := jobs.SanitizeErrorMessage(sendErr.Error())
		exhausted, _, failErr := r.store.FailOrRetry(ctx, n.ID, r.cfg.WorkerID, permanent, safeErr, retryAfter, r.cfg.RetryBase, r.cfg.RetryMax)
		if r.logger != nil {
			r.logger.WarnContext(ctx, "telegram outbox delivery failed; report status preserved",
				slog.String("notification_id", n.ID),
				slog.Int("attempts", n.Attempts),
				slog.Bool("permanent", permanent),
				slog.Bool("exhausted", exhausted),
				slog.String("error", safeErr),
				slog.Any("record_err", failErr),
			)
		}
		return true, nil
	}

	var msgIDPtr *int64
	if msgID > 0 {
		msgIDPtr = &msgID
	}
	if markErr := r.store.MarkSent(ctx, n.ID, r.cfg.WorkerID, msgIDPtr); markErr != nil && r.logger != nil {
		r.logger.WarnContext(ctx, "failed to mark telegram notification SENT",
			slog.String("notification_id", n.ID),
			slog.String("error", markErr.Error()),
		)
	}
	return true, nil
}

// RunLoop polls and sends pending TELEGRAM notifications until ctx is cancelled.
func (r *Runner) RunLoop(ctx context.Context) {
	pollTicker := time.NewTicker(r.cfg.PollInterval)
	defer pollTicker.Stop()

	reapTicker := time.NewTicker(r.cfg.ReaperInterval)
	defer reapTicker.Stop()

	for {
		for {
			if ctx.Err() != nil {
				return
			}
			processed, err := r.ProcessNext(ctx)
			if err != nil {
				if r.logger != nil && ctx.Err() == nil {
					r.logger.ErrorContext(ctx, "outbox poll error", slog.String("error", err.Error()))
				}
				break
			}
			if !processed {
				break
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-reapTicker.C:
			if reaped, err := r.store.ReapStuck(ctx, 20, r.cfg.RetryBase, r.cfg.RetryMax); err != nil && r.logger != nil && ctx.Err() == nil {
				r.logger.ErrorContext(ctx, "outbox reap stuck error", slog.String("error", err.Error()))
			} else if reaped > 0 && r.logger != nil {
				r.logger.WarnContext(ctx, "reaped stuck SENDING notifications", slog.Int("count", reaped))
			}
		case <-pollTicker.C:
		}
	}
}
