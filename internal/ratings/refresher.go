// Package ratings re-checks series stored with a perfect 10 TMDB rating. A 10
// is almost always a brand-new title that had one or two votes on TMDB when
// it was imported; once real votes come in the score drops, but nothing ever
// re-read it, so those series stayed on top of the "top rated" sort for good.
// No Java counterpart — this job is new in the Go service.
package ratings

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/tmdb"
)

// runAt is the Europe/Sofia hour the daily check fires at — a quiet hour for
// both the site and TMDB.
const runAt = 4

// tmdbPause spaces out TMDB calls so one run never bursts their rate limit.
const tmdbPause = 250 * time.Millisecond

type Refresher struct {
	pool *pgxpool.Pool
	tmdb *tmdb.Client
}

func NewRefresher(pool *pgxpool.Pool, tmdbClient *tmdb.Client) *Refresher {
	return &Refresher{pool: pool, tmdb: tmdbClient}
}

// Start runs the check once shortly after boot (Render restarts the instance
// often enough that waiting for 04:00 could skip days) and then daily at
// runAt. Runs until ctx is cancelled.
func (r *Refresher) Start(ctx context.Context) {
	loc, err := time.LoadLocation("Europe/Sofia")
	if err != nil {
		loc = time.UTC
	}

	go func() {
		next := time.Now().Add(time.Minute)
		for {
			timer := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				r.Run(ctx)
			}
			next = nextRun(time.Now().In(loc))
		}
	}()
}

func nextRun(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), runAt, 0, 0, 0, now.Location())
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

type candidate struct {
	id     uuid.UUID
	tmdbID string
	rating string
}

// Run re-reads every 10-rated series from TMDB and stores its current
// vote_average. A series TMDB no longer returns (404) or that still sits at
// 10 is left untouched.
func (r *Refresher) Run(ctx context.Context) {
	candidates, err := r.findPerfectTens(ctx)
	if err != nil {
		log.Printf("ratings: listing 10-rated series failed: %v", err)
		return
	}
	if len(candidates) == 0 {
		return
	}

	updated := 0
	for _, c := range candidates {
		if ctx.Err() != nil {
			return
		}
		body, status, err := r.tmdb.Get(r.tmdb.URL("/3/tv/"+c.tmdbID, ""))
		if err != nil || status != 200 {
			log.Printf("ratings: TMDB series %s: status %d, err %v", c.tmdbID, status, err)
		} else if fresh := tmdb.Str(body, "vote_average"); changed(c.rating, fresh) {
			if _, err := r.pool.Exec(ctx, `UPDATE series SET tmdb_rating = $1 WHERE id = $2`, fresh, c.id); err != nil {
				log.Printf("ratings: updating series %s failed: %v", c.tmdbID, err)
			} else {
				updated++
			}
		}
		time.Sleep(tmdbPause)
	}
	log.Printf("ratings: checked %d series rated 10, updated %d", len(candidates), updated)
}

// findPerfectTens lists series whose stored rating is 10 ("10", "10.0", ...).
func (r *Refresher) findPerfectTens(ctx context.Context) ([]candidate, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, tmdb_id, tmdb_rating
		FROM series
		WHERE tmdb_rating ~ '^[0-9]+(\.[0-9]+)?$'
		  AND CAST(tmdb_rating AS DOUBLE PRECISION) >= 10`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []candidate
	for rows.Next() {
		var c candidate
		var tmdbID *string
		if err := rows.Scan(&c.id, &tmdbID, &c.rating); err != nil {
			return nil, err
		}
		if tmdbID != nil && *tmdbID != "" {
			c.tmdbID = *tmdbID
			list = append(list, c)
		}
	}
	return list, rows.Err()
}

// changed reports whether TMDB's fresh rating is a real, different number —
// "10" vs "10.0" is the same score, and an empty/garbled value never
// overwrites what's stored.
func changed(stored, fresh string) bool {
	f, err := strconv.ParseFloat(strings.TrimSpace(fresh), 64)
	if err != nil {
		return false
	}
	s, err := strconv.ParseFloat(strings.TrimSpace(stored), 64)
	return err != nil || s != f
}
