package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxBindBatch keeps chunked IN (?) queries safely below SQLite's bind parameter ceiling.
	MaxBindBatch = 500

	sqliteConstraintUnique = 2067 // SQLITE_CONSTRAINT_UNIQUE
)

// DBTX abstracts *sql.DB and *sql.Tx so repository queries work both standalone
// and inside multi-step transactions.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// RowScanner is implemented by both *sql.Row and *sql.Rows so a single scan
// function can serve both QueryOne and QueryAll.
type RowScanner interface {
	Scan(dest ...any) error
}

// QueryAll executes query and scans all rows using scan.
// Always returns a non-nil empty slice when no rows match so callers returning
// results to JSON never serialize empty collections as null.
func QueryAll[T any](
	ctx context.Context,
	q DBTX,
	query string,
	scan func(RowScanner) (T, error),
	args ...any,
) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// QueryOne executes a single-row query and reports whether a row was found.
// Translates sql.ErrNoRows into (zero, false, nil) so callers distinguish missing
// records from real database errors without boilerplate.
func QueryOne[T any](
	ctx context.Context,
	q DBTX,
	query string,
	scan func(RowScanner) (T, error),
	args ...any,
) (T, bool, error) {
	item, err := scan(q.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		var zero T
		return zero, false, nil
	}
	if err != nil {
		var zero T
		return zero, false, err
	}
	return item, true, nil
}

// WithTxResult runs fn inside a single SQLite transaction and returns its value
// only after Commit succeeds.
func WithTxResult[T any](ctx context.Context, d *DB, fn func(tx *sql.Tx) (T, error)) (T, error) {
	var result T
	err := d.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		result, txErr = fn(tx)
		return txErr
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

// Placeholders returns n comma-separated SQL bind placeholders (e.g. "?,?,?").
func Placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

// PairPlaceholders returns n comma-separated 2-column tuple placeholders (e.g. "(?,?),(?,?)").
func PairPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("(?,?),", n-1) + "(?,?)"
}

// ToAnyArgs converts a typed slice into []any for variadic SQL bind parameters.
func ToAnyArgs[T any](items []T) []any {
	args := make([]any, len(items))
	for i, item := range items {
		args[i] = item
	}
	return args
}

// ScanScalar scans a single-column row into T (e.g. int, int64, string).
func ScanScalar[T any](s RowScanner) (T, error) {
	var v T
	err := s.Scan(&v)
	return v, err
}

// IDCount holds a grouped (id, count) aggregation row.
type IDCount struct {
	ID    int64
	Count int
}

// ScanIDCount scans a two-column (id, count) aggregation row.
func ScanIDCount(s RowScanner) (IDCount, error) {
	var c IDCount
	err := s.Scan(&c.ID, &c.Count)
	return c, err
}

// IsUniqueErr reports whether err represents a SQLite UNIQUE constraint violation.
func IsUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	type sqliteCoded interface {
		Code() int
	}
	var coded sqliteCoded
	if errors.As(err, &coded) && coded.Code() == sqliteConstraintUnique {
		return true
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
