package series

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/blocklist"
	"lumo-series-svc/internal/models"
)

// The admin's DMCA takedown (takedown.go) against a real Postgres. This
// service has no container setup of its own (lumo-movies-svc's dbtest), so
// point it at a throwaway database:
//
//	docker run -d --rm --name series-test -e POSTGRES_PASSWORD=pw -p 55432:5432 postgres:16
//	SERIES_TEST_DATABASE_URL=postgres://postgres:pw@localhost:55432/postgres go test ./internal/series/ -run Takedown
//
// Skipped when SERIES_TEST_DATABASE_URL is unset. Every test starts from an
// empty schema (dropped and created again) — never point it at a real DB.

const takedownTestSchema = `
DROP TABLE IF EXISTS series_comment_reactions, series_comments, episodes, series_images, series_actors, trending_series, series, blocked_titles CASCADE;
CREATE TABLE series (
	id uuid PRIMARY KEY, title text NOT NULL, tmdb_id text, poster_img_url text, trailer_url text,
	special_text text, search_tag text, genres text, description text, release_date text,
	has_bg_audio boolean NOT NULL DEFAULT false,
	tmdb_rating text, background_img_url text, created_at timestamptz
);
CREATE TABLE series_images (id uuid PRIMARY KEY, image_type text, image_url text, series_id uuid NOT NULL REFERENCES series(id));
CREATE TABLE series_actors (series_id uuid NOT NULL REFERENCES series(id), actor_id uuid NOT NULL, PRIMARY KEY (series_id, actor_id));
CREATE TABLE episodes (
	id uuid PRIMARY KEY, video_url text, poster_img_url text, episode_title text, air_date text,
	description text, runtime text, tmdb_rating text, season text, episode_number text,
	video_urls text, series_id uuid NOT NULL REFERENCES series(id)
);
CREATE TABLE series_comments (id uuid PRIMARY KEY, series_id uuid NOT NULL REFERENCES series(id));
CREATE TABLE series_comment_reactions (id uuid PRIMARY KEY, comment_id uuid NOT NULL REFERENCES series_comments(id));
CREATE TABLE trending_series (id uuid PRIMARY KEY, title text NOT NULL, series_id text NOT NULL);
` + blocklist.Schema

func takedownTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("SERIES_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("SERIES_TEST_DATABASE_URL not set — see takedown_integration_test.go")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, takedownTestSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	return pool
}

func testSeries(title, tmdbID string) *models.Series {
	return &models.Series{
		Title:     title,
		TmdbID:    &tmdbID,
		CreatedAt: time.Now().UTC(),
		AllEpisodes: []models.Episode{
			{Season: sp("1"), EpisodeNumber: sp("1")},
			{Season: sp("1"), EpisodeNumber: sp("2")},
		},
		ImagesList: []models.SeriesImage{{ImageType: "POSTER", ImageURL: "p.jpg"}},
	}
}

func count(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func TestTakedown_RemoveDeletesTheSeriesWithEverythingHangingOffIt(t *testing.T) {
	pool := takedownTestPool(t)
	ctx := context.Background()
	repo := NewRepository(pool)

	s := testSeries("Removed Show", "9001")
	if err := repo.InsertSeries(ctx, s, []uuid.UUID{uuid.New()}); err != nil {
		t.Fatalf("InsertSeries() error = %v", err)
	}
	if err := repo.InsertSeries(ctx, testSeries("Other Show", "9002"), nil); err != nil {
		t.Fatalf("InsertSeries() error = %v", err)
	}
	commentID := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO series_comments (id, series_id) VALUES ($1, $2)`, []any{commentID, s.ID}},
		{`INSERT INTO series_comment_reactions (id, comment_id) VALUES ($1, $2)`, []any{uuid.New(), commentID}},
		{`INSERT INTO trending_series (id, title, series_id) VALUES ($1, 'Removed Show', '9001')`, []any{uuid.New()}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}

	title, removed, err := NewTakedown(pool).Remove(ctx, "9001", "DMCA notice")
	if err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if title != "Removed Show" || removed != 1 {
		t.Fatalf("Remove() = (%q, %d), want (\"Removed Show\", 1)", title, removed)
	}
	for sql, want := range map[string]int{
		`SELECT count(*) FROM series WHERE tmdb_id = '9001'`:                           0,
		`SELECT count(*) FROM episodes WHERE series_id = '` + s.ID.String() + `'`:      0,
		`SELECT count(*) FROM series_images WHERE series_id = '` + s.ID.String() + `'`: 0,
		`SELECT count(*) FROM series_actors`:                                           0,
		`SELECT count(*) FROM series_comments`:                                         0,
		`SELECT count(*) FROM series_comment_reactions`:                                0,
		`SELECT count(*) FROM trending_series`:                                         0,
		`SELECT count(*) FROM blocked_titles WHERE tmdb_id = '9001'`:                   1,
		`SELECT count(*) FROM series WHERE tmdb_id = '9002'`:                           1,
		`SELECT count(*) FROM episodes`:                                                2,
	} {
		if got := count(t, pool, sql); got != want {
			t.Errorf("%s = %d, want %d", sql, got, want)
		}
	}
}

func TestTakedown_BlockedSeriesCanNotBeAddedAgain(t *testing.T) {
	pool := takedownTestPool(t)
	ctx := context.Background()
	repo := NewRepository(pool)

	if _, _, err := NewTakedown(pool).Remove(ctx, "9100", ""); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if err := repo.InsertSeries(ctx, testSeries("Removed Show", "9100"), nil); !errors.Is(err, blocklist.ErrBlocked) {
		t.Fatalf("InsertSeries() of a blocked title = %v, want ErrBlocked", err)
	}
	if got := count(t, pool, `SELECT count(*) FROM series`); got != 0 {
		t.Fatalf("blocked series was inserted (%d rows)", got)
	}

	if restored, err := NewTakedown(pool).Restore(ctx, "9100"); err != nil || !restored {
		t.Fatalf("Restore() = %v, %v", restored, err)
	}
	if err := repo.InsertSeries(ctx, testSeries("Removed Show", "9100"), nil); err != nil {
		t.Fatalf("InsertSeries() after Restore() error = %v", err)
	}
	list, err := NewTakedown(pool).List(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("List() after Restore() = %+v, %v", list, err)
	}
}

func sp(s string) *string { return &s }
