// Package blocklist is the list of series taken down on a copyright (DMCA)
// request — the site admin's "Remove (DMCA)" button, see
// internal/series/takedown.go. A blocked TMDB id can never come back: the
// insert paths (series.Repository.InsertSeries — new series and the
// "check for new episodes" rebuild — and the trending refresh) check it.
package blocklist

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrBlocked is returned by an insert of a blocked title.
var ErrBlocked = errors.New("title was removed on a copyright request and can't be added again")

// Schema creates the table; safe to run on every start.
const Schema = `CREATE TABLE IF NOT EXISTS blocked_titles (
	tmdb_id    text PRIMARY KEY,
	title      text NOT NULL DEFAULT '',
	reason     text NOT NULL DEFAULT '',
	blocked_at timestamptz NOT NULL DEFAULT now()
)`

// EnsureTable creates blocked_titles if it isn't there yet.
func EnsureTable(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, Schema)
	return err
}

// RowQuerier is a pool or a transaction.
type RowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// IsBlocked reports whether this TMDB id was taken down.
func IsBlocked(ctx context.Context, q RowQuerier, tmdbID string) (bool, error) {
	if tmdbID == "" {
		return false, nil
	}
	var blocked bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM blocked_titles WHERE tmdb_id = $1)`, tmdbID).Scan(&blocked)
	return blocked, err
}
