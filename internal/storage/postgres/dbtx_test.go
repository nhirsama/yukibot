package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nhirsama/yukibot/internal/contracts"
)

type testDBTX struct {
	execErr  error
	queryErr error
	row      pgx.Row
}

func (d testDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, d.execErr
}

func (d testDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, d.queryErr
}

func (d testDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row { return d.row }

type testRow struct{ err error }

func (r testRow) Scan(...any) error { return r.err }

func TestMapError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want any
	}{
		{name: "integrity", err: &pgconn.PgError{Code: "23505"}, want: (*contracts.IntegrityViolation)(nil)},
		{name: "database", err: &pgconn.PgError{Code: "08006"}, want: (*contracts.DatabaseError)(nil)},
		{name: "generic database failure", err: errors.New("driver failed"), want: (*contracts.DatabaseError)(nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MapError(tt.err)
			switch tt.want.(type) {
			case *contracts.IntegrityViolation:
				var target *contracts.IntegrityViolation
				if !errors.As(got, &target) {
					t.Fatalf("MapError(%v) = %T, want IntegrityViolation", tt.err, got)
				}
			case *contracts.DatabaseError:
				var target *contracts.DatabaseError
				if !errors.As(got, &target) {
					t.Fatalf("MapError(%v) = %T, want DatabaseError", tt.err, got)
				}
			}
		})
	}
}

func TestMapErrorMapsNoRows(t *testing.T) {
	if got := MapError(pgx.ErrNoRows); got != contracts.ErrNotFound {
		t.Fatalf("MapError(pgx.ErrNoRows) = %v, want ErrNotFound", got)
	}
}

func TestMapErrorPreservesCancellationAndMappedErrors(t *testing.T) {
	if got := MapError(context.Canceled); got != context.Canceled {
		t.Fatalf("MapError(context.Canceled) = %v", got)
	}
	mapped := &contracts.DatabaseError{Err: errors.New("mapped")}
	if got := MapError(mapped); got != mapped {
		t.Fatalf("MapError(mapped) = %v, want original error", got)
	}
}

func TestWrapMapsExecAndScanErrors(t *testing.T) {
	constraintErr := &pgconn.PgError{Code: "23503"}
	wrapped := Wrap(testDBTX{execErr: constraintErr})
	_, err := wrapped.Exec(context.Background(), "INSERT")
	var violation *contracts.IntegrityViolation
	if !errors.As(err, &violation) {
		t.Fatalf("Exec error = %T, want IntegrityViolation", err)
	}

	scanErr := &pgconn.PgError{Code: "22001"}
	wrapped = Wrap(testDBTX{row: testRow{err: scanErr}})
	err = wrapped.QueryRow(context.Background(), "SELECT").Scan(new(string))
	var databaseErr *contracts.DatabaseError
	if !errors.As(err, &databaseErr) {
		t.Fatalf("Scan error = %T, want DatabaseError", err)
	}
}

func TestWrapMapsQueryErrors(t *testing.T) {
	wrapped := Wrap(testDBTX{queryErr: &pgconn.PgError{Code: "08006"}})
	_, err := wrapped.Query(context.Background(), "SELECT")
	var databaseErr *contracts.DatabaseError
	if !errors.As(err, &databaseErr) {
		t.Fatalf("Query error = %T, want DatabaseError", err)
	}
}
