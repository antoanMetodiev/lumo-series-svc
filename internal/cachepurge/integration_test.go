package cachepurge

import (
	"context"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The triggers and the listener against a real Postgres. Point it at a
// throwaway database — every test drops and recreates the catalog tables:
//
//	docker run -d --rm --name cachepurge-test -e POSTGRES_PASSWORD=pw -p 55433:5432 postgres:16
//	CACHEPURGE_TEST_DATABASE_URL=postgres://postgres:pw@localhost:55433/postgres go test ./internal/cachepurge/ -count=1 -v
//
// Skipped when CACHEPURGE_TEST_DATABASE_URL is unset (and with -short).
// Never point it at a real database.

// Both catalogs' tables in one database (the real ones are split, and the
// SQL skips what a database doesn't have — see TestInstallSkipsMissingTables).
// Only the columns the triggers read, plus the bookkeeping ones they ignore.
const testSchema = `
DROP TABLE IF EXISTS movies_images, movies_actors, trending_movies, movies, series_images, series_actors,
	episodes, episode_translations, trending_series, series, title_translations, title_facts,
	actor_translations, actors CASCADE;
DROP FUNCTION IF EXISTS cache_purge_notify() CASCADE;
DROP FUNCTION IF EXISTS cache_purge_version();
CREATE TABLE actors (id uuid PRIMARY KEY, version bigint NOT NULL DEFAULT 0, name_in_real_life text NOT NULL, imdb_id text);
CREATE TABLE actor_translations (imdb_id text, locale text, name text, updated_at timestamptz DEFAULT now(), PRIMARY KEY (imdb_id, locale));
CREATE TABLE movies (id uuid PRIMARY KEY, version bigint NOT NULL DEFAULT 0, title text NOT NULL, tmdb_id text,
	poster_img_url text, subtitle_text_url text, description text,
	has_bg_audio boolean NOT NULL DEFAULT false, players_checked boolean NOT NULL DEFAULT false,
	subtitle_checked_by text[] NOT NULL DEFAULT '{}');
CREATE TABLE movies_images (id uuid PRIMARY KEY, version bigint NOT NULL DEFAULT 0, image_url text, movie_id uuid NOT NULL REFERENCES movies(id) ON DELETE CASCADE);
CREATE TABLE movies_actors (movie_id uuid NOT NULL REFERENCES movies(id) ON DELETE CASCADE, actor_id uuid NOT NULL, PRIMARY KEY (movie_id, actor_id));
CREATE TABLE trending_movies (id uuid PRIMARY KEY, version bigint NOT NULL DEFAULT 0, title text, movie_id text);
CREATE TABLE series (id uuid PRIMARY KEY, title text NOT NULL, tmdb_id text, has_bg_audio boolean NOT NULL DEFAULT false);
CREATE TABLE series_images (id uuid PRIMARY KEY, image_url text, series_id uuid NOT NULL REFERENCES series(id) ON DELETE CASCADE);
CREATE TABLE series_actors (series_id uuid NOT NULL REFERENCES series(id) ON DELETE CASCADE, actor_id uuid NOT NULL, PRIMARY KEY (series_id, actor_id));
CREATE TABLE episodes (id uuid PRIMARY KEY, episode_title text, season text, episode_number text,
	players_checked boolean NOT NULL DEFAULT false, subtitle_checked_by text[] NOT NULL DEFAULT '{}',
	series_id uuid NOT NULL REFERENCES series(id) ON DELETE CASCADE);
CREATE TABLE episode_translations (series_tmdb_id text, season text, episode text, locale text, title text,
	updated_at timestamptz DEFAULT now(), PRIMARY KEY (series_tmdb_id, season, episode, locale));
CREATE TABLE trending_series (id uuid PRIMARY KEY, title text, series_id text);
CREATE TABLE title_translations (kind text, tmdb_id text, locale text, title text, media_checked boolean DEFAULT false,
	updated_at timestamptz DEFAULT now(), PRIMARY KEY (kind, tmdb_id, locale));
CREATE TABLE title_facts (kind text, tmdb_id text, budget text, updated_at timestamptz DEFAULT now(), PRIMARY KEY (kind, tmdb_id));
`

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	url := os.Getenv("CACHEPURGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CACHEPURGE_TEST_DATABASE_URL not set — see integration_test.go")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, testSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if installed, err := Install(ctx, pool); err != nil || !installed {
		t.Fatalf("Install = %v, %v", installed, err)
	}
	return pool
}

// listener is a LISTEN connection the test reads payloads from.
type listener struct {
	t    *testing.T
	conn *pgx.Conn
}

func listen(t *testing.T, pool *pgxpool.Pool) *listener {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		t.Fatal(err)
	}
	return &listener{t: t, conn: conn}
}

// tags gathers every payload that arrives within a short window, as one sorted set.
func (l *listener) tags() []string {
	l.t.Helper()
	set := map[string]bool{}
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		n, err := l.conn.WaitForNotification(ctx)
		cancel()
		if err != nil {
			break
		}
		for _, tag := range strings.Split(n.Payload, ",") {
			set[tag] = true
		}
	}
	out := []string{}
	for tag := range set {
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func expect(t *testing.T, l *listener, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	sort.Strings(want)
	if got := l.tags(); !reflect.DeepEqual(got, want) {
		t.Fatalf("tags = %v, want %v", got, want)
	}
}

const (
	movieID  = "11111111-1111-1111-1111-111111111111"
	seriesID = "22222222-2222-2222-2222-222222222222"
	actorID  = "33333333-3333-3333-3333-333333333333"
)

func TestInstallIsIdempotent(t *testing.T) {
	pool := testPool(t)
	installed, err := Install(context.Background(), pool)
	if err != nil || installed {
		t.Fatalf("second Install = %v, %v; want skipped", installed, err)
	}
	var n int
	_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'cache_purge_trg%'`).Scan(&n)
	if n != 2*len(tables) {
		t.Fatalf("%d triggers, want %d", n, 2*len(tables))
	}
}

func TestMovieAddedPurgesItsPageAndTheLists(t *testing.T) {
	pool := testPool(t)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	expect(t, l, "m:438631", "movies")
}

func TestBgAudioAttachedPurges(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	l := listen(t, pool)
	exec(t, pool, `UPDATE movies SET has_bg_audio = true WHERE id = $1`, movieID)
	expect(t, l, "m:438631", "movies")
}

func TestBookkeepingOnlyUpdatesPurgeNothing(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	exec(t, pool, `INSERT INTO series (id, title, tmdb_id) VALUES ($1, 'Dark', '70523')`, seriesID)
	exec(t, pool, `INSERT INTO episodes (id, season, episode_number, series_id) VALUES (gen_random_uuid(), '1', '1', $1)`, seriesID)
	l := listen(t, pool)
	exec(t, pool, `UPDATE movies SET subtitle_checked_by = array_append(subtitle_checked_by, 'opensubtitles'), version = version + 1`)
	exec(t, pool, `UPDATE episodes SET subtitle_checked_by = '{subdl}'`)
	exec(t, pool, `UPDATE movies SET title = title`) // no-op write
	// the BG audio sync rewrites only rows whose flag changes; none here
	exec(t, pool, `UPDATE movies SET has_bg_audio = COALESCE(tmdb_id = ANY($1::text[]), false)
		WHERE has_bg_audio IS DISTINCT FROM COALESCE(tmdb_id = ANY($1::text[]), false)`, []string{})
	expect(t, l)
}

func TestTranslationUpsertWithSameTextPurgesNothing(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO title_translations (kind, tmdb_id, locale, title) VALUES ('movie', '438631', 'bg', 'Дюн')`)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO title_translations (kind, tmdb_id, locale, title) VALUES ('movie', '438631', 'bg', 'Дюн')
		ON CONFLICT (kind, tmdb_id, locale) DO UPDATE SET title = EXCLUDED.title, updated_at = now()`)
	expect(t, l)
	exec(t, pool, `UPDATE title_translations SET title = 'Дюна' WHERE tmdb_id = '438631'`)
	expect(t, l, "m:438631", "movies")
}

func TestSeriesTranslationAndFactsUseTheRowKind(t *testing.T) {
	pool := testPool(t)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO title_translations (kind, tmdb_id, locale, title) VALUES ('tv', '70523', 'bg', 'Мрак')`)
	expect(t, l, "s:70523", "series")
	exec(t, pool, `INSERT INTO title_facts (kind, tmdb_id, budget) VALUES ('tv', '70523', '0')`)
	expect(t, l, "s:70523") // facts: the details panel only
	exec(t, pool, `INSERT INTO title_facts (kind, tmdb_id, budget) VALUES ('movie', '438631', '1')`)
	expect(t, l, "m:438631")
}

func TestNewEpisodesPurgeTheSeriesPage(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO series (id, title, tmdb_id) VALUES ($1, 'Dark', '70523')`, seriesID)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO episodes (id, season, episode_number, series_id)
		SELECT gen_random_uuid(), '3', g::text, $1 FROM generate_series(1, 8) g`, seriesID)
	expect(t, l, "s:70523")
	exec(t, pool, `INSERT INTO episode_translations (series_tmdb_id, season, episode, locale, title) VALUES ('70523', '3', '1', 'bg', 'Начало')`)
	expect(t, l, "s:70523")
}

func TestEpisodeCheckDeleteAndReAdd(t *testing.T) {
	// "Check for new episodes": the series is deleted (with its rows) and added again.
	pool := testPool(t)
	exec(t, pool, `INSERT INTO series (id, title, tmdb_id) VALUES ($1, 'Dark', '70523')`, seriesID)
	exec(t, pool, `INSERT INTO episodes (id, season, episode_number, series_id) VALUES (gen_random_uuid(), '1', '1', $1)`, seriesID)
	exec(t, pool, `INSERT INTO series_actors (series_id, actor_id) VALUES ($1, $2)`, seriesID, actorID)
	l := listen(t, pool)
	exec(t, pool, `DELETE FROM series WHERE id = $1`, seriesID)
	expect(t, l, "s:70523", "series") // the cast row names an actor not in actors: no a: tag
	exec(t, pool, `INSERT INTO series (id, title, tmdb_id) VALUES (gen_random_uuid(), 'Dark', '70523')`)
	expect(t, l, "s:70523", "series")
}

func TestImagesCastAndActors(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO movies_images (id, image_url, movie_id) VALUES (gen_random_uuid(), 'x.jpg', $1)`, movieID)
	expect(t, l, "m:438631")
	exec(t, pool, `INSERT INTO actors (id, name_in_real_life, imdb_id) VALUES ($1, 'Zendaya', 'nm3918035')`, actorID)
	expect(t, l, "a:nm3918035", "actors") // new actor: their page + the suggestions
	exec(t, pool, `INSERT INTO movies_actors (movie_id, actor_id) VALUES ($1, $2)`, movieID, actorID)
	expect(t, l, "a:nm3918035", "m:438631")
	exec(t, pool, `INSERT INTO actor_translations (imdb_id, locale, name) VALUES ('nm3918035', 'bg', 'Зендая')`)
	expect(t, l, "a:nm3918035")
	exec(t, pool, `UPDATE actors SET version = version + 1, imdb_id = imdb_id WHERE id = $1`, actorID)
	expect(t, l) // bookkeeping only
}

func TestActorEditsPurgeOnlyThatActor(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO actors (id, name_in_real_life, imdb_id) VALUES ($1, 'Zendaya', 'nm3918035')`, actorID)
	exec(t, pool, `ALTER TABLE actors ADD COLUMN biography text`)
	l := listen(t, pool)
	exec(t, pool, `UPDATE actors SET biography = 'Born in Oakland' WHERE id = $1`, actorID)
	expect(t, l, "a:nm3918035") // not the suggestions: the name is the same
	exec(t, pool, `UPDATE actors SET name_in_real_life = 'Zendaya Coleman' WHERE id = $1`, actorID)
	expect(t, l, "a:nm3918035", "actors")
	exec(t, pool, `INSERT INTO actors (id, name_in_real_life, imdb_id) VALUES (gen_random_uuid(), 'No Id', '')`)
	expect(t, l, "actors") // no IMDb id: no page of its own
}

func TestSubtitlesAndOtherNonCardColumnsPurgeOnlyTheTitle(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	l := listen(t, pool)
	exec(t, pool, `UPDATE movies SET subtitle_text_url = 'https://subs/1.vtt' WHERE id = $1`, movieID)
	expect(t, l, "m:438631")
	exec(t, pool, `UPDATE movies SET description = 'Spice' WHERE id = $1`, movieID)
	expect(t, l, "m:438631")
	exec(t, pool, `UPDATE movies SET poster_img_url = '/p.jpg' WHERE id = $1`, movieID)
	expect(t, l, "m:438631", "movies") // on the card
	exec(t, pool, `DELETE FROM movies WHERE id = $1`, movieID)
	expect(t, l, "m:438631", "movies")
}

func TestTrendingRefreshPurgesTheLists(t *testing.T) {
	pool := testPool(t)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO trending_movies (id, title, movie_id) VALUES (gen_random_uuid(), 'Dune', '438631')`)
	expect(t, l, "movies")
	exec(t, pool, `INSERT INTO trending_series (id, title, series_id) VALUES (gen_random_uuid(), 'Dark', '70523')`)
	expect(t, l, "series")
}

func TestTmdbIDChangePurgesOldAndNew(t *testing.T) {
	pool := testPool(t)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '1')`, movieID)
	l := listen(t, pool)
	exec(t, pool, `UPDATE movies SET tmdb_id = '438631' WHERE id = $1`, movieID)
	expect(t, l, "m:1", "m:438631", "movies")
}

func TestRolledBackChangePurgesNothing(t *testing.T) {
	pool := testPool(t)
	l := listen(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	expect(t, l)
}

func TestBulkChangeInOneTransactionIsOneFoldedPayloadSet(t *testing.T) {
	pool := testPool(t)
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) SELECT gen_random_uuid(), 'M' || g, g::text FROM generate_series(1, 300) g`)
	got := l.tags()
	if len(got) != 301 { // 300 m:<id> + movies
		t.Fatalf("%d tags, want 301", len(got))
	}
	if c := Collapse(got); !reflect.DeepEqual(c, []string{"movies", "movies-all"}) {
		t.Fatalf("Collapse = %v", c)
	}
}

func TestInstallSkipsMissingTables(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	// a database with only the movies side (like the real movies DB)
	exec(t, pool, `DROP TABLE series, series_images, series_actors, episodes, episode_translations, trending_series CASCADE`)
	exec(t, pool, `DROP FUNCTION cache_purge_version()`) // force a reinstall
	if installed, err := Install(ctx, pool); err != nil || !installed {
		t.Fatalf("Install on a movies-only DB = %v, %v", installed, err)
	}
	l := listen(t, pool)
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	expect(t, l, "m:438631", "movies")
}

// The whole path the service runs: trigger -> Listen -> Batcher -> Flush -> sender,
// including a dropped LISTEN connection that comes back by itself.
func TestListenerEndToEndAndReconnect(t *testing.T) {
	pool := testPool(t)
	rec := &recorder{}
	b := NewBatcher(rec.send)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Listen(ctx, pool.Config().ConnConfig.Copy(), b, t.Logf)

	waitListening := func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			var n int
			_ = pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE query = 'LISTEN `+Channel+`'`).Scan(&n)
			if n > 0 {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("listener never connected")
	}
	flushUntil := func(want []string) {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			if b.Pending() > 0 {
				_ = b.Flush(ctx)
				got := rec.got()
				if reflect.DeepEqual(got[len(got)-1], want) {
					return
				}
			}
		}
		t.Fatalf("never sent %v; sent %v", want, rec.got())
	}

	waitListening()
	exec(t, pool, `INSERT INTO movies (id, title, tmdb_id) VALUES ($1, 'Dune', '438631')`, movieID)
	flushUntil([]string{"m:438631", "movies"})

	// Aiven restarts, network blips: kill the LISTEN connection.
	exec(t, pool, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE query = 'LISTEN `+Channel+`'`)
	time.Sleep(200 * time.Millisecond)
	waitListening()
	exec(t, pool, `INSERT INTO series (id, title, tmdb_id) VALUES ($1, 'Dark', '70523')`, seriesID)
	flushUntil([]string{"s:70523", "series"})
}
