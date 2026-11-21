package database

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"ilapor/backend/migrations"
)

func TestNewMigratorFromFSValidation(t *testing.T) {
	t.Run("loads embedded migrations 000001_init", func(t *testing.T) {
		entries, err := migrations.Files.ReadDir(".")
		if err != nil {
			t.Fatalf("read embedded migrations dir: %v", err)
		}
		if len(entries) < 2 {
			t.Fatalf("expected at least 2 embedded migration files, got %d", len(entries))
		}
	})

	t.Run("rejects migration missing up.sql", func(t *testing.T) {
		fsys := fstest.MapFS{
			"000001_only_down.down.sql": &fstest.MapFile{Data: []byte("DROP TABLE t;")},
		}
		_, err := NewMigratorFromFS(nil, fsys)
		if err == nil || !strings.Contains(err.Error(), "missing an .up.sql file") {
			t.Fatalf("expected missing .up.sql error, got %v", err)
		}
	})

	t.Run("rejects conflicting migration names for same version", func(t *testing.T) {
		fsys := fstest.MapFS{
			"000001_alpha.up.sql":   &fstest.MapFile{Data: []byte("CREATE TABLE a (id int);")},
			"000001_bravo.down.sql": &fstest.MapFile{Data: []byte("DROP TABLE a;")},
		}
		_, err := NewMigratorFromFS(nil, fsys)
		if err == nil || !strings.Contains(err.Error(), "conflicting migration names") {
			t.Fatalf("expected conflicting names error, got %v", err)
		}
	})
}

func TestPGErrorHelpers(t *testing.T) {
	if !IsNotFound(pgx.ErrNoRows) {
		t.Error("expected IsNotFound(pgx.ErrNoRows) == true")
	}
	if !IsUniqueViolation(&pgconn.PgError{Code: "23505"}) {
		t.Error("expected IsUniqueViolation(23505) == true")
	}
	if !IsForeignKeyViolation(&pgconn.PgError{Code: "23503"}) {
		t.Error("expected IsForeignKeyViolation(23503) == true")
	}
	if !IsCheckViolation(&pgconn.PgError{Code: "23514"}) {
		t.Error("expected IsCheckViolation(23514) == true")
	}
}

func openIsolatedTestDB(t *testing.T) (*DB, context.Context) {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("skipping PostgreSQL integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	adminDB, err := Open(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping PostgreSQL integration test (open failed): %v", err)
	}
	if err := adminDB.Ping(ctx); err != nil {
		adminDB.Close()
		t.Skipf("skipping PostgreSQL integration test (database not reachable): %v", err)
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	schemaName := "test_mig_" + hex.EncodeToString(rnd[:])

	if _, err := adminDB.Pool().Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schemaName)); err != nil {
		adminDB.Close()
		t.Fatalf("create isolated test schema %s: %v", schemaName, err)
	}

	sep := "?"
	if strings.Contains(dbURL, "?") {
		sep = "&"
	}
	scopedURL := dbURL + sep + "search_path=" + schemaName
	scopedDB, err := Open(ctx, scopedURL)
	if err != nil {
		_, _ = adminDB.Pool().Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
		t.Fatalf("open scoped test db: %v", err)
	}

	t.Cleanup(func() {
		scopedDB.Close()
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.Pool().Exec(cleanCtx, fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		adminDB.Close()
	})

	return scopedDB, ctx
}

func TestMigratorLifecycleAndSafety(t *testing.T) {
	db, ctx := openIsolatedTestDB(t)

	migrator, err := NewMigratorFromFS(db.Pool(), migrations.Files)
	if err != nil {
		t.Fatalf("NewMigratorFromFS: %v", err)
	}

	totalMigrations := len(migrator.migrations)
	if totalMigrations < 2 {
		t.Fatalf("expected at least 2 migrations, got %d", totalMigrations)
	}
	highestVersion := migrator.migrations[totalMigrations-1].Version

	// 1. Initial status should be PENDING
	statuses, err := migrator.Status(ctx)
	if err != nil {
		t.Fatalf("initial Status: %v", err)
	}
	if len(statuses) != totalMigrations || statuses[0].Applied {
		t.Fatalf("expected %d pending migrations, got %+v", totalMigrations, statuses)
	}

	// 2. Apply Up from empty schema
	applied, err := migrator.Up(ctx)
	if err != nil {
		t.Fatalf("first Up: %v", err)
	}
	if applied != totalMigrations {
		t.Fatalf("applied = %d, want %d", applied, totalMigrations)
	}

	// 3. Re-running Up must be idempotent (0 applied, no error)
	appliedAgain, err := migrator.Up(ctx)
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if appliedAgain != 0 {
		t.Fatalf("appliedAgain = %d, want 0", appliedAgain)
	}

	// 4. Status must now report APPLIED
	statuses, err = migrator.Status(ctx)
	if err != nil {
		t.Fatalf("Status after Up: %v", err)
	}
	for _, st := range statuses {
		if !st.Applied || st.AppliedAt == nil {
			t.Fatalf("expected migration %d APPLIED with timestamp, got %+v", st.Version, st)
		}
	}

	// 5. Test failed migration rollback: next version creates a table then fails;
	// neither the table nor the failing version in schema_migrations may persist.
	failVer := highestVersion + 1
	failingList := append([]Migration{}, migrator.migrations...)
	failingList = append(failingList, Migration{
		Version: failVer,
		Name:    "broken_migration",
		UpSQL: `
			CREATE TABLE temp_should_rollback (id int primary key);
			SELECT * FROM table_that_does_not_exist_at_all;
		`,
		DownSQL: `DROP TABLE IF EXISTS temp_should_rollback;`,
	})
	failingMigrator, err := NewMigrator(db.Pool(), failingList)
	if err != nil {
		t.Fatalf("NewMigrator with failing v%d: %v", failVer, err)
	}
	if _, err := failingMigrator.Up(ctx); err == nil {
		t.Fatal("expected failing migration to return error, got nil")
	}

	var rollbackTableExists bool
	err = db.Pool().QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			 WHERE table_schema = current_schema() AND table_name = 'temp_should_rollback'
		)`).Scan(&rollbackTableExists)
	if err != nil {
		t.Fatalf("check rolled back table: %v", err)
	}
	if rollbackTableExists {
		t.Fatal("temp_should_rollback exists! Failed migration did not roll back its DDL transaction")
	}

	var failRecorded bool
	err = db.Pool().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, failVer).Scan(&failRecorded)
	if err != nil {
		t.Fatalf("check schema_migrations v%d: %v", failVer, err)
	}
	if failRecorded {
		t.Fatalf("version %d was recorded in schema_migrations despite migration failure", failVer)
	}

	// 6. Test unknown version & inconsistent state detection
	_, err = db.Pool().Exec(ctx, `INSERT INTO schema_migrations (version, name, checksum) VALUES (999, 'future_unknown', 'abc')`)
	if err != nil {
		t.Fatalf("insert unknown version 999: %v", err)
	}
	if _, err := migrator.Up(ctx); !errors.Is(err, ErrUnknownMigrationVersion) {
		t.Fatalf("expected ErrUnknownMigrationVersion on Up, got %v", err)
	}
	if _, err := migrator.Status(ctx); !errors.Is(err, ErrUnknownMigrationVersion) {
		t.Fatalf("expected ErrUnknownMigrationVersion on Status, got %v", err)
	}
	_, _ = db.Pool().Exec(ctx, `DELETE FROM schema_migrations WHERE version = 999`)

	// Corrupt checksum of version 1 and verify ErrInconsistentMigrationState
	var origChecksum string
	_ = db.Pool().QueryRow(ctx, `SELECT checksum FROM schema_migrations WHERE version = 1`).Scan(&origChecksum)
	_, _ = db.Pool().Exec(ctx, `UPDATE schema_migrations SET checksum = 'tampered' WHERE version = 1`)
	if _, err := migrator.Up(ctx); !errors.Is(err, ErrInconsistentMigrationState) {
		t.Fatalf("expected ErrInconsistentMigrationState on tampered checksum, got %v", err)
	}
	_, _ = db.Pool().Exec(ctx, `UPDATE schema_migrations SET checksum = $1 WHERE version = 1`, origChecksum)

	// 7. Safe DownLast: wrong confirmVersion must be rejected
	if _, err := migrator.DownLast(ctx, 99); !errors.Is(err, ErrDownVersionMismatch) {
		t.Fatalf("expected ErrDownVersionMismatch for confirmVersion=99, got %v", err)
	}

	// Roll back all migrations one by one in reverse order
	for i := totalMigrations - 1; i >= 0; i-- {
		ver := migrator.migrations[i].Version
		rolledBack, err := migrator.DownLast(ctx, ver)
		if err != nil {
			t.Fatalf("DownLast(%d): %v", ver, err)
		}
		if rolledBack != ver {
			t.Fatalf("rolledBack = %d, want %d", rolledBack, ver)
		}
	}

	// Calling DownLast when no migrations are applied returns ErrNoAppliedMigrations
	if _, err := migrator.DownLast(ctx, 1); !errors.Is(err, ErrNoAppliedMigrations) {
		t.Fatalf("expected ErrNoAppliedMigrations, got %v", err)
	}

	// Re-apply Up after DownLast to verify reproducibility
	reApplied, err := migrator.Up(ctx)
	if err != nil || reApplied != totalMigrations {
		t.Fatalf("re-apply Up after DownLast: count=%d, err=%v", reApplied, err)
	}
}

func TestSchemaConstraintsAndWithTx(t *testing.T) {
	db, ctx := openIsolatedTestDB(t)

	migrator, err := NewMigratorFromFS(db.Pool(), migrations.Files)
	if err != nil {
		t.Fatalf("NewMigratorFromFS: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatalf("migrator.Up: %v", err)
	}

	// 1. Test WithTx rollback on error
	sentinelErr := errors.New("intentional rollback")
	err = db.WithTx(ctx, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx,
			`INSERT INTO users (email, password_hash, full_name, role) VALUES ($1, $2, $3, $4)`,
			"rollback@campus.local", "hash", "Rollback User", "REPORTER",
		)
		if execErr != nil {
			return execErr
		}
		return sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("WithTx error = %v, want %v", err, sentinelErr)
	}

	var count int
	_ = db.Pool().QueryRow(ctx, `SELECT count(*) FROM users WHERE email = 'rollback@campus.local'`).Scan(&count)
	if count != 0 {
		t.Fatalf("expected rolled back user count = 0, got %d", count)
	}

	// 2. Test WithTx commit and case-insensitive unique email constraint
	var reporterID string
	err = db.WithTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO users (email, password_hash, full_name, role) VALUES ($1, $2, $3, $4) RETURNING id`,
			"Student@Campus.Local", "hash", "Mahasiswa Satu", "REPORTER",
		).Scan(&reporterID)
	})
	if err != nil {
		t.Fatalf("insert reporter user: %v", err)
	}

	_, err = db.Pool().Exec(ctx,
		`INSERT INTO users (email, password_hash, full_name, role) VALUES ($1, $2, $3, $4)`,
		"student@campus.local", "hash", "Duplicate Email", "REPORTER",
	)
	if !IsUniqueViolation(err) {
		t.Fatalf("expected case-insensitive unique violation on email, got %v", err)
	}

	// 3. Test reports CHECK constraints:
	// - NEEDS_REVIEW requires needs_review_at & review_due_at (and allows NULL priority_score)
	_, err = db.Pool().Exec(ctx,
		`INSERT INTO reports (reporter_id, description, location_note, status, ai_status)
		 VALUES ($1, 'Kerusakan lampu koridor gedung utama', 'Gedung A Lt 1', 'NEEDS_REVIEW', 'FAILED')`,
		reporterID,
	)
	if !IsCheckViolation(err) {
		t.Fatalf("expected check violation when NEEDS_REVIEW is missing review_due_at, got %v", err)
	}

	// Valid NEEDS_REVIEW with NULL priority_score and NULL location_category succeeds
	var reviewReportID string
	err = db.Pool().QueryRow(ctx,
		`INSERT INTO reports (reporter_id, description, location_note, status, ai_status, needs_review_at, review_due_at)
		 VALUES ($1, 'Kerusakan lampu koridor gedung utama', 'Gedung A Lt 1', 'NEEDS_REVIEW', 'FAILED', now(), now() + interval '15 minutes')
		 RETURNING id`,
		reporterID,
	).Scan(&reviewReportID)
	if err != nil {
		t.Fatalf("valid NEEDS_REVIEW insert failed: %v", err)
	}

	// - DISPATCHED without category & priority must fail CHECK constraint
	_, err = db.Pool().Exec(ctx,
		`INSERT INTO reports (reporter_id, description, location_note, status, ai_status)
		 VALUES ($1, 'AC ruang kelas tidak dingin sama sekali', 'Ruang 2.01', 'DISPATCHED', 'COMPLETED')`,
		reporterID,
	)
	if !IsCheckViolation(err) {
		t.Fatalf("expected check violation when DISPATCHED is missing category/priority, got %v", err)
	}

	// 4. Test jobs CHECK constraint: PROCESSING requires locked_by and lease_expires_at
	_, err = db.Pool().Exec(ctx,
		`INSERT INTO jobs (type, payload, status) VALUES ('AI_ANALYSIS', '{"report_id":"123"}', 'PROCESSING')`,
	)
	if !IsCheckViolation(err) {
		t.Fatalf("expected check violation when job is PROCESSING without lease, got %v", err)
	}

	// 5. Test partial unique index report_assignments_active_uq (prevents double active assignment)
	var tech1ID, tech2ID string
	_ = db.Pool().QueryRow(ctx,
		`INSERT INTO technicians (full_name, specialization, telegram_user_id, onboarding_status)
		 VALUES ('Teknisi Kelas 1', 'CLASSROOM', 10001, 'ACTIVE') RETURNING id`,
	).Scan(&tech1ID)
	_ = db.Pool().QueryRow(ctx,
		`INSERT INTO technicians (full_name, specialization, telegram_user_id, onboarding_status)
		 VALUES ('Teknisi Kelas 2', 'CLASSROOM', 10002, 'ACTIVE') RETURNING id`,
	).Scan(&tech2ID)

	_, err = db.Pool().Exec(ctx,
		`INSERT INTO report_assignments (report_id, technician_id, via) VALUES ($1, $2, 'TELEGRAM')`,
		reviewReportID, tech1ID,
	)
	if err != nil {
		t.Fatalf("first active assignment failed: %v", err)
	}

	_, err = db.Pool().Exec(ctx,
		`INSERT INTO report_assignments (report_id, technician_id, via) VALUES ($1, $2, 'TELEGRAM')`,
		reviewReportID, tech2ID,
	)
	if !IsUniqueViolation(err) {
		t.Fatalf("expected partial unique index violation on second active assignment, got %v", err)
	}
}
