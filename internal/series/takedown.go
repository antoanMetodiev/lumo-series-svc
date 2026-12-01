package series

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Takedown backs the site admin's "Remove (DMCA)" button (my-app
// app/api/admin/remove-title, which checks the admin and calls these with
// the internal service secret — "/admin" is a protected path):
//
//	POST /admin/remove-title   {tmdbId, reason}  → {title, removed}
//	POST /admin/restore-title  {tmdbId}          → {restored}
//	GET  /admin/blocked-titles                   → [{tmdbId, title, reason, blockedAt}]
//
// Removing deletes the series (every row with that TMDB id, with its
// episodes, comments, reactions, images and cast links — the same rows
// DeleteByID removes) and its trending entry, and blocks the TMDB id so
// nothing can add it back. Restoring only lifts the block.
type Takedown struct {
	pool *pgxpool.Pool
}

func NewTakedown(pool *pgxpool.Pool) *Takedown { return &Takedown{pool: pool} }

var tmdbIDPattern = regexp.MustCompile(`^\d+$`)

// BlockedTitle is one row of GET /admin/blocked-titles.
type BlockedTitle struct {
	TmdbID    string    `json:"tmdbId"`
	Title     string    `json:"title"`
	Reason    string    `json:"reason"`
	BlockedAt time.Time `json:"blockedAt"`
}

// Remove blocks tmdbID and deletes the series. Removing a title that isn't
// in the catalog (anymore) still blocks it, with removed = 0.
func (t *Takedown) Remove(ctx context.Context, tmdbID, reason string) (title string, removed int64, err error) {
	tx, err := t.pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback(ctx)

	for _, q := range []string{
		`SELECT title FROM series WHERE tmdb_id = $1 LIMIT 1`,
		`SELECT title FROM trending_series WHERE series_id = $1 LIMIT 1`,
	} {
		if err := tx.QueryRow(ctx, q, tmdbID).Scan(&title); err == nil {
			break
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", 0, err
		}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO blocked_titles (tmdb_id, title, reason) VALUES ($1, $2, $3)
		ON CONFLICT (tmdb_id) DO UPDATE SET reason = EXCLUDED.reason`, tmdbID, title, reason); err != nil {
		return "", 0, err
	}

	// Children first, in FK-safe order — DeleteByID's statements, by TMDB id.
	for _, q := range []string{
		`DELETE FROM series_comment_reactions WHERE comment_id IN (
			SELECT c.id FROM series_comments c JOIN series s ON s.id = c.series_id WHERE s.tmdb_id = $1)`,
		`DELETE FROM series_comments WHERE series_id IN (SELECT id FROM series WHERE tmdb_id = $1)`,
		`DELETE FROM episodes WHERE series_id IN (SELECT id FROM series WHERE tmdb_id = $1)`,
		`DELETE FROM series_images WHERE series_id IN (SELECT id FROM series WHERE tmdb_id = $1)`,
		`DELETE FROM series_actors WHERE series_id IN (SELECT id FROM series WHERE tmdb_id = $1)`,
	} {
		if _, err := tx.Exec(ctx, q, tmdbID); err != nil {
			return "", 0, err
		}
	}
	res, err := tx.Exec(ctx, `DELETE FROM series WHERE tmdb_id = $1`, tmdbID)
	if err != nil {
		return "", 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM trending_series WHERE series_id = $1`, tmdbID); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return title, res.RowsAffected(), nil
}

// Restore lifts the block on tmdbID; false if it wasn't blocked.
func (t *Takedown) Restore(ctx context.Context, tmdbID string) (bool, error) {
	res, err := t.pool.Exec(ctx, `DELETE FROM blocked_titles WHERE tmdb_id = $1`, tmdbID)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() > 0, nil
}

// List returns every blocked title, newest first.
func (t *Takedown) List(ctx context.Context) ([]BlockedTitle, error) {
	rows, err := t.pool.Query(ctx, `SELECT tmdb_id, title, reason, blocked_at FROM blocked_titles ORDER BY blocked_at DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (BlockedTitle, error) {
		var b BlockedTitle
		err := row.Scan(&b.TmdbID, &b.Title, &b.Reason, &b.BlockedAt)
		return b, err
	})
}

// Register wires the /admin routes.
func (t *Takedown) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /admin/remove-title", t.removeTitle)
	mux.HandleFunc("POST /admin/restore-title", t.restoreTitle)
	mux.HandleFunc("GET /admin/blocked-titles", t.blockedTitles)
	mux.HandleFunc("GET /admin/actor-translation-stats", t.actorTranslationStats)
	mux.HandleFunc("GET /admin/translation-stats", t.translationStats)
	mux.HandleFunc("GET /admin/user-comments", t.userComments)
}

type takedownRequest struct {
	TmdbID string `json:"tmdbId"`
	Reason string `json:"reason"`
}

func decodeTakedown(w http.ResponseWriter, r *http.Request) (takedownRequest, bool) {
	var req takedownRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return req, false
	}
	req.TmdbID = strings.TrimSpace(req.TmdbID)
	if !tmdbIDPattern.MatchString(req.TmdbID) {
		http.Error(w, "a numeric tmdbId is required", http.StatusBadRequest)
		return req, false
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if len(req.Reason) > 500 {
		req.Reason = req.Reason[:500]
	}
	return req, true
}

func (t *Takedown) removeTitle(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeTakedown(w, r)
	if !ok {
		return
	}
	title, removed, err := t.Remove(r.Context(), req.TmdbID, req.Reason)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"title": title, "removed": removed})
}

func (t *Takedown) restoreTitle(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeTakedown(w, r)
	if !ok {
		return
	}
	restored, err := t.Restore(r.Context(), req.TmdbID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"restored": restored})
}

func (t *Takedown) blockedTitles(w http.ResponseWriter, r *http.Request) {
	list, err := t.List(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, list)
}
