package actors

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ACTORS_TEST_DATABASE_URL=postgres://postgres:pw@localhost:15433/postgres?sslmode=disable go test ./internal/actors
func TestPurgeWithoutImage(t *testing.T) {
	dsn := os.Getenv("ACTORS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ACTORS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`DROP TABLE IF EXISTS ` + castTable + `, actor_translations, actors, ` + titleTable + ` CASCADE`)
	exec(`CREATE TABLE ` + titleTable + ` (id uuid PRIMARY KEY, title text NOT NULL, tmdb_id text, created_at timestamptz NOT NULL DEFAULT now())`)
	exec(`CREATE TABLE actors (id uuid PRIMARY KEY, imdb_id text, image_url text, name_in_real_life text)`)
	exec(`CREATE TABLE ` + castTable + ` (` + titleCol + ` uuid NOT NULL REFERENCES ` + titleTable + `(id), actor_id uuid NOT NULL REFERENCES actors(id), PRIMARY KEY (` + titleCol + `, actor_id))`)
	exec(`CREATE TABLE actor_translations (imdb_id text NOT NULL, locale text NOT NULL, name text, PRIMARY KEY (imdb_id, locale))`)
	exec(`INSERT INTO ` + titleTable + ` VALUES
		('00000000-0000-0000-0000-000000000001', 'Mixed cast', '1', now()),
		('00000000-0000-0000-0000-000000000002', 'Only faceless', '2', now())`)
	exec(`INSERT INTO actors VALUES
		('10000000-0000-0000-0000-000000000001', 'nm1', '/a.jpg', 'Has Photo'),
		('10000000-0000-0000-0000-000000000002', 'nm2', NULL, 'No Photo'),
		('10000000-0000-0000-0000-000000000003', 'nm3', '  ', 'Blank Photo')`)
	exec(`INSERT INTO ` + castTable + ` VALUES
		('00000000-0000-0000-0000-000000000001', '10000000-0000-0000-0000-000000000001'),
		('00000000-0000-0000-0000-000000000001', '10000000-0000-0000-0000-000000000002'),
		('00000000-0000-0000-0000-000000000002', '10000000-0000-0000-0000-000000000003')`)
	exec(`INSERT INTO actor_translations VALUES ('nm1','bg','Със снимка'), ('nm2','bg','Без снимка')`)

	res, err := PurgeWithoutImage(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if res.Actors != 2 || res.Links != 2 || res.Translations != 1 {
		t.Fatalf("removed %+v, want 2 actors, 2 links, 1 translation", res)
	}
	if res.TitlesWithoutCast != 1 || len(res.Examples) != 1 || res.Examples[0] != "Only faceless (tmdb 2)" {
		t.Fatalf("left without cast: %d %v", res.TitlesWithoutCast, res.Examples)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM actors`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("actors left = %d (%v), want only the one with a photo", left, err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM actor_translations WHERE imdb_id = 'nm1'`).Scan(&left); err != nil || left != 1 {
		t.Fatal("the translation of the actor with a photo must stay")
	}

	// Second run: nothing to do. Without actor_translations: still works.
	exec(`DROP TABLE actor_translations`)
	res, err = PurgeWithoutImage(ctx, pool)
	if err != nil || res.Actors != 0 || res.Links != 0 {
		t.Fatalf("second run: %+v %v", res, err)
	}
}
