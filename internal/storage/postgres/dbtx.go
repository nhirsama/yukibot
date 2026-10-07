package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nhirsama/yukibot/internal/contracts"
	"github.com/nhirsama/yukibot/internal/storage/dbsql"
)

// Database exposes sqlc queries and driver-neutral transaction boundaries.
type Database interface {
	dbsql.DBTX
	Transactor
}

// Transactor runs a callback in a database transaction without exposing pgx.Tx.
type Transactor interface {
	WithinTransaction(context.Context, func(dbsql.DBTX) error) error
}

// Wrap adds driver-neutral error translation to a sqlc-compatible connection.
func Wrap(db dbsql.DBTX) dbsql.DBTX {
	return dbtx{DBTX: db}
}

// MapError converts PostgreSQL failures into the storage error contract.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, contracts.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
		return contracts.ErrNotFound
	}
	var databaseErr *contracts.DatabaseError
	var integrityErr *contracts.IntegrityViolation
	if errors.As(err, &databaseErr) || errors.As(err, &integrityErr) {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if len(pgErr.Code) >= 2 && pgErr.Code[:2] == "23" {
			return &contracts.IntegrityViolation{Err: err}
		}
		return &contracts.DatabaseError{Err: err}
	}
	return &contracts.DatabaseError{Err: err}
}

type dbtx struct{ dbsql.DBTX }

func (d dbtx) Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	tag, err := d.DBTX.Exec(ctx, sql, args...)
	return tag, MapError(err)
}

func (d dbtx) Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	rows, err := d.DBTX.Query(ctx, sql, args...)
	if err != nil {
		return nil, MapError(err)
	}
	return rowsWithMappedErrors{Rows: rows}, nil
}

func (d dbtx) QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row {
	return rowWithMappedErrors{Row: d.DBTX.QueryRow(ctx, sql, args...)}
}

type rowsWithMappedErrors struct{ pgx.Rows }

func (r rowsWithMappedErrors) Scan(dest ...any) error {
	return MapError(r.Rows.Scan(dest...))
}

func (r rowsWithMappedErrors) Err() error { return MapError(r.Rows.Err()) }

type rowWithMappedErrors struct{ pgx.Row }

func (r rowWithMappedErrors) Scan(dest ...any) error {
	return MapError(r.Row.Scan(dest...))
}
