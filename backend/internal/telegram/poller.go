package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"ilapor/backend/internal/platform/database"
)

// PollerAdvisoryLockKey is the fixed PostgreSQL session-level advisory lock key ensuring
// at most one Telegram Long Polling worker instance runs getUpdates at any time ([D-07]).
const PollerAdvisoryLockKey int64 = 29638797409644372

// UpdateProcessor processes one incoming Telegram Update.
type UpdateProcessor interface {
	HandleUpdate(ctx context.Context, upd Update)
}

// PollerConfig controls long polling timeouts and standby retry intervals.
type PollerConfig struct {
	PollTimeout     time.Duration
	StandbyInterval time.Duration
	ErrorBackoff    time.Duration
	AdvisoryLockKey int64
}

// Poller runs a singleton Telegram Long Polling loop guarded by a PostgreSQL session-level
// advisory lock on a dedicated *pgxpool.Conn and persists offset in telegram_state (id = 1).
type Poller struct {
	db      *database.DB
	bot     BotAPI
	handler UpdateProcessor
	logger  *slog.Logger
	cfg     PollerConfig
}

// NewPoller constructs a singleton Telegram Long Poller.
func NewPoller(db *database.DB, bot BotAPI, handler UpdateProcessor, logger *slog.Logger, cfg PollerConfig) *Poller {
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = 30 * time.Second
	}
	if cfg.StandbyInterval <= 0 {
		cfg.StandbyInterval = 5 * time.Second
	}
	if cfg.ErrorBackoff <= 0 {
		cfg.ErrorBackoff = 3 * time.Second
	}
	if cfg.AdvisoryLockKey == 0 {
		cfg.AdvisoryLockKey = PollerAdvisoryLockKey
	}
	return &Poller{
		db:      db,
		bot:     bot,
		handler: handler,
		logger:  logger,
		cfg:     cfg,
	}
}

// Run blocks until ctx is cancelled, contending for the PostgreSQL session advisory lock and
// running getUpdates only while this instance exclusively owns the lock.
func (p *Poller) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}

		acquired, err := p.runWhileHoldingLock(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && p.logger != nil {
			p.logger.WarnContext(ctx, "telegram poller lock cycle ended with error", slog.String("error", err.Error()))
		}

		wait := p.cfg.StandbyInterval
		if acquired {
			wait = p.cfg.ErrorBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (p *Poller) runWhileHoldingLock(ctx context.Context) (bool, error) {
	conn, err := p.db.Pool().Acquire(ctx)
	if err != nil {
		return false, fmt.Errorf("acquire dedicated connection for telegram advisory lock: %w", err)
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, p.cfg.AdvisoryLockKey).Scan(&locked); err != nil {
		return false, fmt.Errorf("try telegram advisory lock: %w", err)
	}
	if !locked {
		if p.logger != nil {
			p.logger.InfoContext(ctx, "telegram poller standby: another instance holds the advisory lock")
		}
		return false, nil
	}

	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, p.cfg.AdvisoryLockKey)
	}()

	if p.logger != nil {
		p.logger.InfoContext(ctx, "telegram poller acquired singleton advisory lock; starting long polling",
			slog.String("poll_timeout", p.cfg.PollTimeout.String()),
		)
	}

	lastUpdateID, err := loadLastUpdateID(ctx, conn)
	if err != nil {
		return true, err
	}

	pollTimeoutSec := int(p.cfg.PollTimeout / time.Second)
	if pollTimeoutSec < 1 {
		pollTimeoutSec = 1
	}

	backoff := p.cfg.ErrorBackoff
	for {
		if ctx.Err() != nil {
			return true, nil
		}

		// Verify the lock-holding PostgreSQL session connection is still healthy before calling getUpdates.
		pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
		pingErr := conn.Ping(pingCtx)
		cancelPing()
		if pingErr != nil {
			return true, fmt.Errorf("advisory lock connection lost: %w", pingErr)
		}

		pollCtx, cancelPoll := context.WithTimeout(ctx, p.cfg.PollTimeout+15*time.Second)
		updates, pollErr := p.bot.GetUpdates(pollCtx, lastUpdateID+1, pollTimeoutSec)
		cancelPoll()

		if pollErr != nil {
			if ctx.Err() != nil || errors.Is(pollErr, context.Canceled) {
				return true, nil
			}
			wait := backoff
			if ra := extractRetryAfter(pollErr); ra > wait {
				wait = ra
			}
			if p.logger != nil {
				p.logger.WarnContext(ctx, "telegram getUpdates error; backing off",
					slog.String("error", pollErr.Error()),
					slog.String("backoff", wait.String()),
				)
			}
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
			select {
			case <-ctx.Done():
				return true, nil
			case <-time.After(wait):
			}
			continue
		}

		backoff = p.cfg.ErrorBackoff

		for _, upd := range updates {
			if upd.UpdateID <= lastUpdateID {
				continue
			}
			p.safeProcess(ctx, upd)
			lastUpdateID = upd.UpdateID
			if saveErr := saveLastUpdateID(ctx, conn, lastUpdateID); saveErr != nil {
				return true, fmt.Errorf("persist telegram_state last_update_id: %w", saveErr)
			}
		}
	}
}

func (p *Poller) safeProcess(ctx context.Context, upd Update) {
	defer func() {
		if rec := recover(); rec != nil && p.logger != nil {
			p.logger.ErrorContext(ctx, "recovered panic while handling telegram update",
				slog.Int64("update_id", upd.UpdateID),
				slog.Any("panic", rec),
			)
		}
	}()
	p.handler.HandleUpdate(ctx, upd)
}

func loadLastUpdateID(ctx context.Context, conn *pgxpool.Conn) (int64, error) {
	if _, err := conn.Exec(ctx, `
		INSERT INTO telegram_state (id, last_update_id, updated_at)
		VALUES (1, 0, now())
		ON CONFLICT (id) DO NOTHING
	`); err != nil {
		return 0, fmt.Errorf("init telegram_state row: %w", err)
	}
	var lastID int64
	if err := conn.QueryRow(ctx, `SELECT last_update_id FROM telegram_state WHERE id = 1`).Scan(&lastID); err != nil {
		return 0, fmt.Errorf("read telegram_state last_update_id: %w", err)
	}
	return lastID, nil
}

func saveLastUpdateID(ctx context.Context, conn *pgxpool.Conn, lastID int64) error {
	_, err := conn.Exec(ctx, `
		UPDATE telegram_state
		   SET last_update_id = GREATEST(last_update_id, $1),
		       updated_at = now()
		 WHERE id = 1
	`, lastID)
	return err
}
