package series

import (
	"context"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/dbindex"
)

// The title search was rewritten (2026-12-03) from an OR with a subquery to
// a UNION that can use the trigram indexes, and the suggestions now look in
// the Bulgarian titles too. These tests run the old SQL and the repository's
// new SQL on the same rows.
//
//	docker run -d --rm --name dbindex-test -e POSTGRES_PASSWORD=pw -p 15433:5432 postgres:16
//	DBINDEX_TEST_DATABASE_URL=postgres://postgres:pw@localhost:15433/postgres go test ./internal/series/ -run Search -count=1 -v
//
// Skipped without the variable, with -short, and for any host but localhost.

const oldFullCondition = `(LOWER(title) LIKE LOWER('%' || $1 || '%') OR LOWER(search_tag) LIKE LOWER('%' || $1 || '%')
	OR tmdb_id IN (SELECT tmdb_id FROM title_translations WHERE kind = 'tv' AND LOWER(title) LIKE LOWER('%' || $1 || '%')))`

// What the suggestions should find now: the old suggestions (English title)
// plus the translated titles — but not search_tag, which they never used.
const titleOrTranslationCondition = `(title ILIKE '%' || $1 || '%'
	OR tmdb_id IN (SELECT tmdb_id FROM title_translations WHERE kind = 'tv' AND LOWER(title) LIKE LOWER('%' || $1 || '%')))`

const searchSchema = `
DROP TABLE IF EXISTS series_actors, episodes, series, title_translations, actor_translations, actors CASCADE;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE TABLE actors (id uuid PRIMARY KEY, name_in_real_life text NOT NULL, imdb_id text);
CREATE TABLE actor_translations (imdb_id text, locale text, name text, PRIMARY KEY (imdb_id, locale));
CREATE TABLE title_translations (kind text, tmdb_id text, locale text, title text, PRIMARY KEY (kind, tmdb_id, locale));
CREATE TABLE series (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), title varchar(255) NOT NULL, tmdb_id varchar(255),
	poster_img_url text NOT NULL DEFAULT 'p', release_date varchar(255), tmdb_rating varchar(255), genres varchar(255),
	special_text text, has_bg_audio boolean, search_tag varchar(255), created_at timestamptz DEFAULT now());
CREATE TABLE episodes (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), series_id uuid NOT NULL REFERENCES series(id),
	players_checked boolean NOT NULL DEFAULT false, air_date varchar(255));

INSERT INTO series (title, tmdb_id, search_tag) VALUES
	('Game of Thrones', '1399', 'got westeros'), ('House of the Dragon', '94997', NULL), ('The Body', '1001', NULL),
	('Trinity', '294607', 'Тринити'), ('Bad Monkey', '201', NULL), ('O''Hara', '7', NULL), ('100% Real', '8', NULL),
	('Under_score', '9', NULL), ('Без превод', NULL, NULL), ('Blade Runner 2099', '2099', NULL);
INSERT INTO title_translations VALUES
	('tv', '1399', 'bg', 'Игра на тронове'), ('tv', '94997', 'bg', 'Домът на дракона'), ('tv', '1001', 'bg', 'Тялото'),
	('tv', '201', 'bg', 'Лоша маймуна'),
	('movie', '1399', 'bg', 'Филм, не сериал'),  -- another kind must never match
	('tv', '555', 'bg', 'Превод без сериал');
`

var searchTerms = []string{"thron", "THRON", "of", "тялото", "ТЯЛО", "игра", "тронове", "маймуна", "westeros", "тринити",
	"дракона", "a", "", "%", "_", "100%", "o'h", "2099", "филм", "превод", "zzz"}

func searchPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	raw := os.Getenv("DBINDEX_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("DBINDEX_TEST_DATABASE_URL not set — see search_integration_test.go")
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
	if _, err := pool.Exec(ctx, searchSchema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if _, _, err := dbindex.Ensure(ctx, pool, dbindex.Series); err != nil {
		t.Fatal(err)
	}
	return pool
}

func idsOf(t *testing.T, pool *pgxpool.Pool, query string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func TestSearchFindsTheSameAsBefore(t *testing.T) {
	pool := searchPool(t)
	repo := NewRepository(pool)
	ctx := context.Background()

	for _, term := range searchTerms {
		want := idsOf(t, pool, `SELECT id::text FROM series WHERE `+oldFullCondition, term)

		var wantCount int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM series WHERE `+oldFullCondition, term).Scan(&wantCount); err != nil {
			t.Fatal(err)
		}
		gotCount, err := repo.FindSeriesCountByTitle(ctx, term)
		if err != nil || gotCount != wantCount {
			t.Errorf("%q: count %d (%v), want %d", term, gotCount, err, wantCount)
		}

		full, err := repo.FindByTitleOrSearchTag(ctx, term)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range full {
			got = append(got, s.ID.String())
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q: full search %v, want %v", term, got, want)
		}
	}
}

func TestSuggestionsAlsoFindBulgarianTitles(t *testing.T) {
	pool := searchPool(t)
	repo := NewRepository(pool)
	ctx := context.Background()

	for _, term := range searchTerms {
		want := idsOf(t, pool, `SELECT id::text FROM series WHERE `+titleOrTranslationCondition, term)
		page, err := repo.SearchSeriesMatchingResults(ctx, term, 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range page {
			got = append(got, s.ID.String())
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q: suggestions %v, want %v", term, got, want)
		}
	}

	// The case that was broken: typing the Bulgarian title.
	page, err := repo.SearchSeriesMatchingResults(ctx, "Тялото", 10, 0)
	if err != nil || len(page) != 1 || page[0].Title != "The Body" {
		t.Fatalf("\"Тялото\" suggested %+v (%v)", page, err)
	}
	// search_tag stays out of the suggestions, as before.
	if page, _ := repo.SearchSeriesMatchingResults(ctx, "westeros", 10, 0); len(page) != 0 {
		t.Fatalf("search_tag leaked into suggestions: %+v", page)
	}
}

func TestSuggestionsPageInTitleOrder(t *testing.T) {
	pool := searchPool(t)
	repo := NewRepository(pool)
	var titles []string
	for offset := 0; offset < 10; offset += 2 {
		page, err := repo.SearchSeriesMatchingResults(context.Background(), "e", 2, offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range page {
			titles = append(titles, s.Title)
		}
	}
	if !slices.IsSorted(titles) || len(titles) < 5 {
		t.Fatalf("pages not in title order: %v", titles)
	}
}
