package database

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nhirsama/yukibot/internal/storage/dbsql"
	"github.com/nhirsama/yukibot/internal/storage/postgres"
)

var _ postgres.Database = (*DB)(nil)

type errRow struct{ err error }

func (e errRow) Scan(...any) error { return e.err }

func (db *DB) closed() error {
	if db == nil || db.pool == nil {
		return errors.New("database is not open")
	}
	return nil
}

// Exec implements the sqlc DBTX port.
func (db *DB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if err := db.closed(); err != nil {
		return pgconn.CommandTag{}, postgres.MapError(err)
	}
	tag, err := db.pool.Exec(ctx, sql, args...)
	return tag, postgres.MapError(err)
}

// Query implements the sqlc DBTX port.
func (db *DB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if err := db.closed(); err != nil {
		return nil, postgres.MapError(err)
	}
	return postgres.Wrap(db.pool).Query(ctx, sql, args...)
}

// QueryRow implements the sqlc DBTX port.
func (db *DB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if err := db.closed(); err != nil {
		return errRow{err: postgres.MapError(err)}
	}
	return postgres.Wrap(db.pool).QueryRow(ctx, sql, args...)
}

// WithinTransaction runs fn in one transaction and exposes only sqlc's driver-neutral interface.
func (db *DB) WithinTransaction(ctx context.Context, fn func(dbsql.DBTX) error) error {
	if err := db.closed(); err != nil {
		return postgres.MapError(err)
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return postgres.MapError(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(postgres.Wrap(tx)); err != nil {
		return err
	}
	return postgres.MapError(tx.Commit(ctx))
}
