package dbindex

import (
	"context"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Ensure against a real Postgres. Point it at a throwaway local database —
// every test drops and recreates the tables it uses:
//
//	docker run -d --rm --name dbindex-test -e POSTGRES_PASSWORD=pw -p 15433:5432 postgres:16
//	DBINDEX_TEST_DATABASE_URL=postgres://postgres:pw@localhost:15433/postgres go test ./internal/dbindex/ -count=1 -v
//
// (55433 is reserved on Windows.) Skipped when the variable is unset, with
// -short, and for any host but localhost — never point it at a real database.
// The same file is in lumo-movies-svc and lumo-series-svc.

// Both catalogs' tables in one database, with the legacy indexes and the
// doubled Hibernate foreign keys the real movies database has.
const testSchema = `
DROP TABLE IF EXISTS movies_actors, movies, title_translations, actor_translations, actors, episodes, series CASCADE;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE TABLE actors (id uuid PRIMARY KEY, name_in_real_life text NOT NULL, imdb_id text);
CREATE TABLE actor_translations (imdb_id text, locale text, name text, PRIMARY KEY (imdb_id, locale));
CREATE INDEX actor_translations_name_lower_idx ON actor_translations (lower(name));
CREATE TABLE title_translations (kind text, tmdb_id text, locale text, title text, description text, PRIMARY KEY (kind, tmdb_id, locale));
CREATE INDEX title_translations_title_lower_idx ON title_translations (lower(title));
CREATE TABLE movies (id uuid PRIMARY KEY, title varchar(255) NOT NULL, tmdb_id varchar(255), created_at timestamptz DEFAULT now(),
	players_checked boolean NOT NULL DEFAULT false);
CREATE TABLE movies_actors (movie_id uuid NOT NULL, actor_id uuid NOT NULL);
ALTER TABLE movies_actors ADD CONSTRAINT fk_movies_actors_actor FOREIGN KEY (actor_id) REFERENCES actors(id);
ALTER TABLE movies_actors ADD CONSTRAINT fk_movies_actors_movie FOREIGN KEY (movie_id) REFERENCES movies(id);
ALTER TABLE movies_actors ADD CONSTRAINT fklexe564x1fi4ssje5wcuii3v2 FOREIGN KEY (actor_id) REFERENCES actors(id);
ALTER TABLE movies_actors ADD CONSTRAINT fko40lc9yirox8um5poaxhw6ak0 FOREIGN KEY (movie_id) REFERENCES movies(id);
CREATE TABLE series (id uuid PRIMARY KEY, title varchar(255) NOT NULL, tmdb_id varchar(255));
CREATE TABLE episodes (id uuid PRIMARY KEY, series_id uuid NOT NULL REFERENCES series(id), players_checked boolean NOT NULL DEFAULT false,
	air_date varchar(255));
`

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	raw := os.Getenv("DBINDEX_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("DBINDEX_TEST_DATABASE_URL not set — see integration_test.go")
	}
	if u, err := url.Parse(raw); err != nil || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
		t.Fatal("DBINDEX_TEST_DATABASE_URL must be a local throwaway database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, testSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	return pool
}

func indexes(t *testing.T, pool *pgxpool.Pool) map[string]bool {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT c.relname, i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		var valid bool
		if err := rows.Scan(&name, &valid); err != nil {
			t.Fatal(err)
		}
		out[name] = valid
	}
	return out
}

func foreignKeys(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT conname FROM pg_constraint WHERE contype = 'f' AND conrelid = 'movies_actors'::regclass ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		out = append(out, n)
	}
	return out
}

func ensure(t *testing.T, pool *pgxpool.Pool, plan []Step) Result {
	t.Helper()
	res, locked, err := Ensure(context.Background(), pool, plan)
	if err != nil || !locked {
		t.Fatalf("Ensure = locked %v, %v", locked, err)
	}
	for name, err := range res.Failed {
		if name != "pg_stat_statements" { // a plain test Postgres may lack it
			t.Errorf("%s failed: %v", name, err)
		}
	}
	return res
}

func both() []Step { return append(append([]Step{}, Movies...), Series...) }

func TestCreatesEveryIndexAndDropsTheUselessOnes(t *testing.T) {
	pool := testPool(t)
	res := ensure(t, pool, both())

	got := indexes(t, pool)
	for _, want := range []string{"title_translations_title_trgm", "actors_name_trgm", "movies_title_index", "movies_unchecked_idx",
		"idx_series_title_trgm", "episodes_unchecked_idx", "episodes_air_date_idx"} {
		if valid, ok := got[want]; !ok || !valid {
			t.Errorf("index %s: present %v valid %v", want, ok, valid)
		}
	}
	for _, gone := range []string{"title_translations_title_lower_idx", "actor_translations_name_lower_idx"} {
		if _, ok := got[gone]; ok {
			t.Errorf("%s should be dropped", gone)
		}
		if !slices.Contains(res.Dropped, gone) {
			t.Errorf("Dropped %v lacks %s", res.Dropped, gone)
		}
	}
}

func TestSecondRunChangesNothing(t *testing.T) {
	pool := testPool(t)
	ensure(t, pool, both())
	before := indexes(t, pool)
	res := ensure(t, pool, both())
	if len(res.Created)+len(res.Rebuilt)+len(res.Dropped) != 0 {
		t.Fatalf("second run did work: %+v", res)
	}
	if after := indexes(t, pool); len(after) != len(before) {
		t.Fatalf("indexes changed: %v -> %v", before, after)
	}
}

func TestDuplicateForeignKeysGoTheNamedTwinsStay(t *testing.T) {
	pool := testPool(t)
	ensure(t, pool, Movies)
	got := foreignKeys(t, pool)
	want := []string{"fk_movies_actors_actor", "fk_movies_actors_movie"}
	if !slices.Equal(got, want) {
		t.Fatalf("foreign keys = %v, want %v", got, want)
	}
	// The references are still checked.
	_, err := pool.Exec(context.Background(), `INSERT INTO movies_actors VALUES (gen_random_uuid(), gen_random_uuid())`)
	if err == nil || !strings.Contains(err.Error(), "foreign key") {
		t.Fatalf("insert of a dangling row: %v", err)
	}
}

func TestALoneForeignKeyIsNeverDropped(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `ALTER TABLE movies_actors DROP CONSTRAINT fk_movies_actors_actor, DROP CONSTRAINT fk_movies_actors_movie`); err != nil {
		t.Fatal(err)
	}
	res := ensure(t, pool, Movies)
	if got := foreignKeys(t, pool); len(got) != 2 {
		t.Fatalf("foreign keys = %v (dropped %v)", got, res.Dropped)
	}
}

func TestAnInvalidIndexIsRebuilt(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	ensure(t, pool, Movies)
	// What a failed CREATE INDEX CONCURRENTLY leaves behind.
	if _, err := pool.Exec(ctx, `UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'movies_unchecked_idx'::regclass`); err != nil {
		t.Fatal(err)
	}
	res := ensure(t, pool, Movies)
	if !slices.Equal(res.Rebuilt, []string{"movies_unchecked_idx"}) {
		t.Fatalf("Rebuilt = %v", res.Rebuilt)
	}
	if !indexes(t, pool)["movies_unchecked_idx"] {
		t.Fatal("still invalid")
	}
}

func TestMissingTablesAreSkipped(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DROP TABLE episodes, series`); err != nil {
		t.Fatal(err)
	}
	res := ensure(t, pool, Series)
	for _, name := range []string{"idx_series_title_trgm", "episodes_unchecked_idx", "episodes_air_date_idx"} {
		if !slices.Contains(res.Skipped, name) {
			t.Errorf("%s not skipped: %+v", name, res)
		}
	}
}

func TestOnlyOneInstanceWorks(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	_, locked, err := Ensure(ctx, pool, Movies)
	if err != nil || locked {
		t.Fatalf("Ensure while locked = %v, %v", locked, err)
	}
	if _, ok := indexes(t, pool)["movies_unchecked_idx"]; ok {
		t.Fatal("worked without the lock")
	}
	_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", lockKey)
}

const seedSQL = `
INSERT INTO movies (id, title, tmdb_id, players_checked) SELECT gen_random_uuid(), 'Movie ' || g || ' ' || md5(g::text), g::text, g % 500 <> 0 FROM generate_series(1, 6000) g;
-- With its descriptions the real table is ~9 MB; the planner only prefers the
-- trigram index over reading the whole kind when the table is that heavy.
INSERT INTO title_translations SELECT 'movie', g::text, 'bg', 'Филм ' || g || ' ' || md5(g::text), repeat(md5(g::text), 40) FROM generate_series(1, 6000) g;
INSERT INTO actors SELECT gen_random_uuid(), 'Actor ' || md5(g::text), 'nm' || g FROM generate_series(1, 20000) g;
INSERT INTO series SELECT gen_random_uuid(), 'Series ' || md5(g::text), g::text FROM generate_series(1, 900) g;
INSERT INTO episodes SELECT gen_random_uuid(), (SELECT id FROM series LIMIT 1), g % 1000 = 0, '2020-01-01'::date + (g % 2500) FROM generate_series(1, 40000) g;
ANALYZE;`

// The point of it all: the scraper's poll and the searches can use the new
// indexes (seq scans off, so the tiny test tables don't hide it).
func TestQueriesCanUseTheIndexes(t *testing.T) {
	pool := testPool(t)
	ensure(t, pool, both())
	ctx := context.Background()
	// Realistic sizes and statistics (one kind per database, like the real ones).
	if _, err := pool.Exec(ctx, seedSQL); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"movies_unchecked_idx":          `SELECT tmdb_id FROM movies WHERE players_checked = false AND tmdb_id IS NOT NULL ORDER BY created_at LIMIT 50`,
		"movies_title_index":            `SELECT id FROM movies WHERE title ILIKE '%' || 'dune' || '%'`,
		"title_translations_title_trgm": `SELECT tmdb_id FROM title_translations WHERE kind = 'movie' AND title ILIKE '%' || 'падин' || '%'`,
		"actors_name_trgm":              `SELECT id FROM actors WHERE name_in_real_life ILIKE '%' || 'bander' || '%'`,
		"idx_series_title_trgm":         `SELECT id FROM series WHERE LOWER(title) LIKE LOWER('%' || 'Throne' || '%')`,
		"episodes_unchecked_idx":        `SELECT id FROM episodes WHERE players_checked = false`,
		"episodes_air_date_idx":         `SELECT id FROM episodes WHERE air_date >= '2026-11-01' AND air_date <= '2026-12-03'`,
	}
	for index, query := range cases {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = tx.Exec(ctx, "SET LOCAL enable_seqscan = off")
		var plan strings.Builder
		rows, err := tx.Query(ctx, "EXPLAIN "+query)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			plan.WriteString(line + "\n")
		}
		rows.Close()
		_ = tx.Rollback(ctx)
		if !strings.Contains(plan.String(), index) {
			t.Errorf("%s not used:\n%s", index, plan.String())
		}
	}
}
