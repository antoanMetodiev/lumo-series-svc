package semantic

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Needs Postgres with pgvector:
//
//	docker run -d --rm --name sem-pg -e POSTGRES_PASSWORD=pw -p 15433:5432 pgvector/pgvector:pg16
//	SEMANTIC_TEST_DATABASE_URL=postgres://postgres:pw@localhost:15433/postgres?sslmode=disable go test ./internal/semantic
func TestIndexAndSearchWithPgvector(t *testing.T) {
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
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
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
	if err := s.EnsureTable(ctx); err != nil {
		t.Fatalf("EnsureTable twice: %v", err)
	}
	var hnsw bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'title_embeddings_hnsw' AND indexdef LIKE '%hnsw%vector_cosine_ops%')`).Scan(&hnsw); err != nil || !hnsw {
		t.Fatalf("HNSW index missing (%v)", err)
	}

	// No title_translations table yet: still works.
	if n, err := s.IndexBatch(ctx, 2); err != nil || n != 2 {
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

	got, err := s.Search(ctx, "космос", 3)
	if err != nil || len(got) != 3 || got[0] != "00000000-0000-0000-0000-00000000000b" {
		t.Fatalf("Search(космос) = %v, %v; want the space movie first", got, err)
	}
	got, _ = s.Search(ctx, "обир", 3)
	if got[2] != "00000000-0000-0000-0000-00000000000b" {
		t.Fatalf("Search(обир) = %v, want the space movie last", got)
	}
	if got, _ := s.Search(ctx, "обир", 1); len(got) != 1 {
		t.Fatalf("k=1 returned %d", len(got))
	}

	// More titles than HNSW's default ef_search (40): k = 300 still gets them all.
	for i := 0; i < 60; i++ {
		exec(fmt.Sprintf(`INSERT INTO sem_titles VALUES ('10000000-0000-0000-0000-%012d', NULL, 'T%d', 'Drama', 'heist number %d', now())`, i, i, i))
	}
	for {
		n, err := s.IndexBatch(ctx, 25)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	if got, _ := s.Search(ctx, "обир", 300); len(got) != 63 {
		t.Fatalf("k=300 over 63 titles returned %d (ef_search not raised?)", len(got))
	}

	// Rows of deleted titles go away.
	exec(`DELETE FROM sem_titles WHERE id = '00000000-0000-0000-0000-00000000000b'`)
	if n, err := s.Cleanup(ctx); err != nil || n != 1 {
		t.Fatalf("Cleanup = %d, %v; want 1", n, err)
	}
}
