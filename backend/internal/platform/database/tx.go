package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL SQLSTATE codes for integrity constraint violations.
const (
	pgCodeUniqueViolation     = "23505"
	pgCodeForeignKeyViolation = "23503"
	pgCodeCheckViolation      = "23514"
)

// Querier is satisfied by both *pgxpool.Pool and pgx.Tx so repositories can run
// either standalone or inside a service-managed transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// WithTx executes fn inside a database transaction.
// If fn returns an error or panics, the transaction is rolled back.
func (d *DB) WithTx(ctx context.Context, fn func(tx pgx.Tx) error) (err error) {
	if d == nil || d.pool == nil {
		return errors.New("database pool is not initialized")
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// IsNotFound reports whether err is pgx.ErrNoRows.
func IsNotFound(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

// IsUniqueViolation reports whether err is a PostgreSQL 23505 unique constraint violation.
func IsUniqueViolation(err error) bool {
	return hasPGCode(err, pgCodeUniqueViolation)
}

// IsForeignKeyViolation reports whether err is a PostgreSQL 23503 foreign key violation.
func IsForeignKeyViolation(err error) bool {
	return hasPGCode(err, pgCodeForeignKeyViolation)
}

// IsCheckViolation reports whether err is a PostgreSQL 23514 check constraint violation.
func IsCheckViolation(err error) bool {
	return hasPGCode(err, pgCodeCheckViolation)
}

func hasPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == code
	}
	return false
}
