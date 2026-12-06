package semantic

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SEMANTIC_TEST_DATABASE_URL=postgres://postgres:pw@localhost:15433/postgres?sslmode=disable go test ./internal/semantic
func TestIndexBatchAndLoad(t *testing.T) {
	dsn := os.Getenv("SEMANTIC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SEMANTIC_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	cfg := Config{TitleTable: "sem_titles", Kind: "movie"}
	exec(`DROP TABLE IF EXISTS sem_titles, title_embeddings, title_translations`)
	exec(`CREATE TABLE sem_titles (id uuid PRIMARY KEY, tmdb_id text, title text, genres text, description text, created_at timestamptz DEFAULT now())`)
	exec(`INSERT INTO sem_titles VALUES
		('00000000-0000-0000-0000-00000000000a', '1', 'The Job', 'Crime', 'A crew plans a casino heist.', now()),
		('00000000-0000-0000-0000-00000000000b', '2', 'Far Away', 'Sci-Fi', 'A lonely trip through space.', now()),
		('00000000-0000-0000-0000-00000000000c', '3', 'Без превод', 'Drama', 'Nothing special.', now())`)

	emb := &fakeEmbedder{}
	s := NewWith(cfg, pool, emb)
	if err := s.EnsureTable(ctx); err != nil {
		t.Fatal(err)
	}
	// No title_translations table yet: still works.
	n, err := s.IndexBatch(ctx, 2)
	if err != nil || n != 2 {
		t.Fatalf("IndexBatch = %d, %v; want 2", n, err)
	}
	// With translations: the Bulgarian text is part of what gets embedded.
	exec(`CREATE TABLE title_translations (kind text, locale text, tmdb_id text, title text, description text)`)
	exec(`INSERT INTO title_translations VALUES ('movie', 'bg', '3', 'Обир', 'Голям обир.')`)
	if n, err := s.IndexBatch(ctx, 10); err != nil || n != 1 {
		t.Fatalf("second batch = %d, %v; want the last 1", n, err)
	}
	if n, _ := s.IndexBatch(ctx, 10); n != 0 {
		t.Fatalf("third batch = %d, want 0 (all done)", n)
	}
	got, err := s.Search(ctx, "обир", 3)
	if err != nil || len(got) != 3 {
		t.Fatalf("Search = %v, %v", got, err)
	}
	if got[2] != "00000000-0000-0000-0000-00000000000b" {
		t.Fatalf("Search(обир) = %v, want the space movie last", got)
	}

	// A fresh service loads the stored vectors; deleted titles' rows go away.
	exec(`DELETE FROM sem_titles WHERE id = '00000000-0000-0000-0000-00000000000b'`)
	s2 := NewWith(cfg, pool, emb)
	if err := s2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if s2.index.Len() != 2 {
		t.Fatalf("loaded %d vectors, want 2", s2.index.Len())
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM title_embeddings`).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("title_embeddings rows = %d, want 2 (orphan removed)", rows)
	}
}
