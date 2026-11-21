package database

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Advisory lock key dedicated to schema migrations ("ILAPOR_M").
const migrationAdvisoryLockKey int64 = 0x494c41504f525f4d

var (
	// ErrUnknownMigrationVersion indicates the database has a version in schema_migrations
	// that does not exist in the known migration files.
	ErrUnknownMigrationVersion = errors.New("unknown migration version in database")

	// ErrInconsistentMigrationState indicates a gap in applied versions or a name/checksum mismatch.
	ErrInconsistentMigrationState = errors.New("inconsistent migration state in database")

	// ErrNoAppliedMigrations indicates DownLast was called when no migrations are applied.
	ErrNoAppliedMigrations = errors.New("no applied migrations to roll back")

	// ErrDownVersionMismatch indicates the caller's confirmVersion does not match the active database version.
	ErrDownVersionMismatch = errors.New("confirm version does not match active migration version")

	// ErrMissingDownSQL indicates the target migration does not have a .down.sql script.
	ErrMissingDownSQL = errors.New("missing down migration script")
)

var migrationFilePattern = regexp.MustCompile(`^(\d+)_([a-zA-Z0-9_-]+)\.(up|down)\.sql$`)

// Migration represents a single versioned up/down SQL migration pair.
type Migration struct {
	Version    int64
	Name       string
	UpSQL      string
	DownSQL    string
	UpChecksum string
}

// MigrationStatus describes the current state of a single versioned migration.
type MigrationStatus struct {
	Version   int64
	Name      string
	Applied   bool
	AppliedAt *time.Time
}

// Migrator executes versioned SQL migrations safely using PostgreSQL advisory locks
// and per-migration database transactions.
type Migrator struct {
	pool       *pgxpool.Pool
	migrations []Migration
}

// NewMigratorFromFS parses and validates versioned *.up.sql and *.down.sql files from fsys.
func NewMigratorFromFS(pool *pgxpool.Pool, fsys fs.FS) (*Migrator, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migration directory: %w", err)
	}

	byVersion := make(map[int64]*Migration)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		matches := migrationFilePattern.FindStringSubmatch(entry.Name())
		if matches == nil {
			continue
		}
		ver, err := strconv.ParseInt(matches[1], 10, 64)
		if err != nil || ver <= 0 {
			return nil, fmt.Errorf("invalid migration version in %s", entry.Name())
		}
		name := matches[2]
		direction := matches[3]

		rawBytes, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration file %s: %w", entry.Name(), err)
		}
		content := strings.TrimSpace(string(rawBytes))

		m, exists := byVersion[ver]
		if !exists {
			m = &Migration{Version: ver, Name: name}
			byVersion[ver] = m
		} else if m.Name != name {
			return nil, fmt.Errorf("conflicting migration names for version %d: %q vs %q", ver, m.Name, name)
		}

		if direction == "up" {
			m.UpSQL = content
			sum := sha256.Sum256([]byte(content))
			m.UpChecksum = hex.EncodeToString(sum[:])
		} else {
			m.DownSQL = content
		}
	}

	migrations := make([]Migration, 0, len(byVersion))
	for _, m := range byVersion {
		if m.UpSQL == "" {
			return nil, fmt.Errorf("migration version %d (%s) is missing an .up.sql file", m.Version, m.Name)
		}
		migrations = append(migrations, *m)
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].Version < migrations[j].Version
	})

	return NewMigrator(pool, migrations)
}

// NewMigrator constructs a Migrator from an explicit slice of Migration definitions.
func NewMigrator(pool *pgxpool.Pool, migrations []Migration) (*Migrator, error) {
	if pool == nil {
		return nil, errors.New("migrator requires a non-nil database pool")
	}
	copied := make([]Migration, len(migrations))
	copy(copied, migrations)
	sort.Slice(copied, func(i, j int) bool {
		return copied[i].Version < copied[j].Version
	})

	for i, m := range copied {
		if m.Version <= 0 {
			return nil, fmt.Errorf("migration version must be positive, got %d", m.Version)
		}
		if i > 0 && copied[i-1].Version == m.Version {
			return nil, fmt.Errorf("duplicate migration version %d", m.Version)
		}
		if strings.TrimSpace(m.UpSQL) == "" {
			return nil, fmt.Errorf("migration %d (%s) has empty UpSQL", m.Version, m.Name)
		}
		if m.UpChecksum == "" {
			sum := sha256.Sum256([]byte(strings.TrimSpace(m.UpSQL)))
			copied[i].UpChecksum = hex.EncodeToString(sum[:])
		}
	}

	return &Migrator{pool: pool, migrations: copied}, nil
}

// Up applies all pending migrations in ascending order.
// Each migration runs inside its own database transaction alongside the schema_migrations update.
// If any migration fails, its transaction rolls back completely and execution stops.
func (m *Migrator) Up(ctx context.Context) (appliedCount int, err error) {
	err = m.withAdvisoryLock(ctx, func(conn *pgxpool.Conn) error {
		if err := m.ensureTrackingTable(ctx, conn); err != nil {
			return err
		}
		applied, err := m.verifyAndLoadApplied(ctx, conn)
		if err != nil {
			return err
		}

		for _, mig := range m.migrations {
			if _, ok := applied[mig.Version]; ok {
				continue
			}
			if err := m.applyOneUp(ctx, conn, mig); err != nil {
				return err
			}
			appliedCount++
		}
		return nil
	})
	return appliedCount, err
}

// DownLast rolls back the currently active (highest applied) migration version inside a transaction.
// For safety, confirmVersion must equal the currently active database version; otherwise it refuses to run.
func (m *Migrator) DownLast(ctx context.Context, confirmVersion int64) (rolledBackVersion int64, err error) {
	err = m.withAdvisoryLock(ctx, func(conn *pgxpool.Conn) error {
		if err := m.ensureTrackingTable(ctx, conn); err != nil {
			return err
		}
		applied, err := m.verifyAndLoadApplied(ctx, conn)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			return ErrNoAppliedMigrations
		}

		// Highest applied version is the active version
		var activeVersion int64
		for v := range applied {
			if v > activeVersion {
				activeVersion = v
			}
		}

		if confirmVersion != activeVersion {
			return fmt.Errorf("%w: active database version is %d, got confirmVersion=%d",
				ErrDownVersionMismatch, activeVersion, confirmVersion)
		}

		var target Migration
		for _, mig := range m.migrations {
			if mig.Version == activeVersion {
				target = mig
				break
			}
		}
		if strings.TrimSpace(target.DownSQL) == "" {
			return fmt.Errorf("%w for version %d (%s)", ErrMissingDownSQL, target.Version, target.Name)
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin down transaction for %d: %w", target.Version, err)
		}
		defer func() {
			_ = tx.Rollback(ctx)
		}()

		if _, err := tx.Exec(ctx, target.DownSQL); err != nil {
			return fmt.Errorf("execute down migration %d (%s): %w", target.Version, target.Name, err)
		}
		tag, err := tx.Exec(ctx, `DELETE FROM schema_migrations WHERE version = $1`, target.Version)
		if err != nil {
			return fmt.Errorf("remove schema_migrations version %d: %w", target.Version, err)
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("%w: expected 1 row deleted from schema_migrations, got %d",
				ErrInconsistentMigrationState, tag.RowsAffected())
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit down migration %d: %w", target.Version, err)
		}
		rolledBackVersion = target.Version
		return nil
	})
	return rolledBackVersion, err
}

// Status verifies the database migration state and returns the status of all known migrations.
func (m *Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	var statuses []MigrationStatus
	err := m.withAdvisoryLock(ctx, func(conn *pgxpool.Conn) error {
		if err := m.ensureTrackingTable(ctx, conn); err != nil {
			return err
		}
		applied, err := m.verifyAndLoadApplied(ctx, conn)
		if err != nil {
			return err
		}
		statuses = make([]MigrationStatus, 0, len(m.migrations))
		for _, mig := range m.migrations {
			st := MigrationStatus{
				Version: mig.Version,
				Name:    mig.Name,
			}
			if rec, ok := applied[mig.Version]; ok {
				st.Applied = true
				t := rec.appliedAt
				st.AppliedAt = &t
			}
			statuses = append(statuses, st)
		}
		return nil
	})
	return statuses, err
}

type appliedRecord struct {
	version   int64
	name      string
	checksum  string
	appliedAt time.Time
}

func (m *Migrator) applyOneUp(ctx context.Context, conn *pgxpool.Conn, mig Migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction for migration %d: %w", mig.Version, err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, mig.UpSQL); err != nil {
		return fmt.Errorf("execute up migration %d (%s): %w", mig.Version, mig.Name, err)
	}

	_, err = tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES ($1, $2, $3, now())`,
		mig.Version, mig.Name, mig.UpChecksum,
	)
	if err != nil {
		return fmt.Errorf("record schema_migrations for %d (%s): %w", mig.Version, mig.Name, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %d (%s): %w", mig.Version, mig.Name, err)
	}
	return nil
}

func (m *Migrator) ensureTrackingTable(ctx context.Context, conn *pgxpool.Conn) error {
	_, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version     bigint PRIMARY KEY,
			name        text NOT NULL,
			checksum    text NOT NULL,
			applied_at  timestamptz NOT NULL DEFAULT now()
		)
	`)
	if err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}
	return nil
}

func (m *Migrator) verifyAndLoadApplied(ctx context.Context, conn *pgxpool.Conn) (map[int64]appliedRecord, error) {
	rows, err := conn.Query(ctx, `SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version ASC`)
	if err != nil {
		return nil, fmt.Errorf("query schema_migrations: %w", err)
	}
	defer rows.Close()

	knownByVersion := make(map[int64]Migration, len(m.migrations))
	for _, mig := range m.migrations {
		knownByVersion[mig.Version] = mig
	}

	applied := make(map[int64]appliedRecord)
	var orderedVersions []int64

	for rows.Next() {
		var rec appliedRecord
		if err := rows.Scan(&rec.version, &rec.name, &rec.checksum, &rec.appliedAt); err != nil {
			return nil, fmt.Errorf("scan schema_migrations: %w", err)
		}
		known, ok := knownByVersion[rec.version]
		if !ok {
			return nil, fmt.Errorf("%w: database contains version %d (%s) not present in migration files",
				ErrUnknownMigrationVersion, rec.version, rec.name)
		}
		if rec.name != known.Name {
			return nil, fmt.Errorf("%w: version %d name mismatch (db=%q, file=%q)",
				ErrInconsistentMigrationState, rec.version, rec.name, known.Name)
		}
		if rec.checksum != known.UpChecksum {
			return nil, fmt.Errorf("%w: version %d (%s) checksum mismatch (migration file was modified after being applied)",
				ErrInconsistentMigrationState, rec.version, rec.name)
		}
		applied[rec.version] = rec
		orderedVersions = append(orderedVersions, rec.version)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema_migrations: %w", err)
	}

	// Verify there are no gaps: the N applied migrations must match the first N known migrations.
	for i, appliedVer := range orderedVersions {
		expectedVer := m.migrations[i].Version
		if appliedVer != expectedVer {
			return nil, fmt.Errorf("%w: missing migration version %d before applied version %d",
				ErrInconsistentMigrationState, expectedVer, appliedVer)
		}
	}

	return applied, nil
}

func (m *Migrator) withAdvisoryLock(ctx context.Context, fn func(conn *pgxpool.Conn) error) error {
	conn, err := m.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for migration lock: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationAdvisoryLockKey); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrationAdvisoryLockKey)
	}()

	return fn(conn)
}
