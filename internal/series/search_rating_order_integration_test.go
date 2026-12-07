package series

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"
)

// Search results, best rated first (owner, 2026-12-07): the title search puts
// an exact title on top, then ranks by tmdb_rating; the description search
// ranks each group of aboutRatingBucket closest titles by rating.
// Runs on searchPool's database (see search_integration_test.go).

func TestTitleSearch_ExactTitleFirstThenBestRated(t *testing.T) {
	pool := searchPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO series (title, tmdb_id, tmdb_rating, search_tag) VALUES
			('Dark', 'd1', '8.4', NULL), ('Dark Matter', 'd2', '7.6', NULL),
			('Dark Winds', 'd3', '7.9', NULL), ('The Dark Crystal', 'd4', '8.1', NULL),
			('Darkly Unrated', 'd5', NULL, NULL), ('Tagged Only', 'd6', '9.9', 'darkness tag');
		INSERT INTO title_translations VALUES ('tv', 'd2', 'bg', 'Тъмно'), ('tv', 'd1', 'bg', 'Тъмното');`); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(pool)
	suggest := func(term string, limit, offset int) []string {
		t.Helper()
		got, err := repo.SearchSeriesMatchingResults(ctx, term, limit, offset)
		if err != nil {
			t.Fatalf("SearchSeriesMatchingResults(%q): %v", term, err)
		}
		out := []string{}
		for _, s := range got {
			out = append(out, s.Title)
		}
		return out
	}
	full := func(term string) []string {
		t.Helper()
		got, err := repo.FindByTitleOrSearchTag(ctx, term)
		if err != nil {
			t.Fatalf("FindByTitleOrSearchTag(%q): %v", term, err)
		}
		out := []string{}
		for _, s := range got {
			out = append(out, s.Title)
		}
		return out
	}

	cases := []struct {
		term        string
		suggestions []string
		page        []string // the search page also matches search_tag
	}{
		{"dark",
			[]string{"Dark", "The Dark Crystal", "Dark Winds", "Dark Matter", "Darkly Unrated"},
			[]string{"Dark", "Tagged Only", "The Dark Crystal", "Dark Winds", "Dark Matter", "Darkly Unrated"}},
		{"DAR",
			[]string{"Dark", "The Dark Crystal", "Dark Winds", "Dark Matter", "Darkly Unrated"},
			[]string{"Tagged Only", "Dark", "The Dark Crystal", "Dark Winds", "Dark Matter", "Darkly Unrated"}},
		// An exact Bulgarian title beats a better rated one.
		{"тъмно", []string{"Dark Matter", "Dark"}, []string{"Dark Matter", "Dark"}},
	}
	for _, c := range cases {
		if got := suggest(c.term, 50, 0); !slices.Equal(got, c.suggestions) {
			t.Errorf("suggestions %q = %v, want %v", c.term, got, c.suggestions)
		}
		if got := full(c.term); !slices.Equal(got, c.page) {
			t.Errorf("search page %q = %v, want %v", c.term, got, c.page)
		}
	}

	var paged []string
	for off := 0; off < 6; off++ {
		paged = append(paged, suggest("dar", 1, off)...)
	}
	if want := cases[1].suggestions; !slices.Equal(paged, want) {
		t.Errorf("paged dar = %v, want %v", paged, want)
	}
}

func TestDiscoverAbout_EachGroupBestRatedFirst(t *testing.T) {
	pool := searchPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS title_facts (kind text, tmdb_id text, networks jsonb);
		CREATE TABLE IF NOT EXISTS series_actors (series_id uuid, actor_id uuid)`); err != nil {
		t.Fatal(err)
	}
	// 35 series ranked by similarity A01 … A35; rating rises with the rank.
	n := 35
	ranked := make([]string, n)
	for i := range n {
		rating := fmt.Sprintf("%.1f", 5+float64(i)*0.1)
		if i == 4 {
			rating = ""
		}
		if err := pool.QueryRow(ctx,
			`INSERT INTO series (title, tmdb_id, tmdb_rating, release_date) VALUES ($1, $2, NULLIF($3, ''), '2020-01-01') RETURNING id::text`,
			fmt.Sprintf("A%02d", i+1), fmt.Sprint(90000+i), rating).Scan(&ranked[i]); err != nil {
			t.Fatal(err)
		}
	}
	repo := NewRepository(pool)
	page := func(year *string, size, offset int) []string {
		t.Helper()
		got, err := repo.DiscoverSeries(ctx, nil, year, nil, nil, nil, false, size, offset, ranked)
		if err != nil {
			t.Fatalf("DiscoverSeries: %v", err)
		}
		out := []string{}
		for _, s := range got {
			out = append(out, s.Title)
		}
		return out
	}

	want := expectedAboutOrder(t, n)
	if got := page(nil, 100, 0); !slices.Equal(got, want) {
		t.Fatalf("order = %v\nwant    %v", got, want)
	}
	if got := append(page(nil, 24, 0), page(nil, 24, 24)...); !slices.Equal(got, want) {
		t.Fatalf("pages 1+2 = %v, want %v", got, want)
	}

	if _, err := pool.Exec(ctx, `UPDATE series SET release_date = '1999-05-05' WHERE title IN ('A02', 'A07', 'A33')`); err != nil {
		t.Fatal(err)
	}
	year := "1999"
	if got, want := page(&year, 10, 0), []string{"A07", "A02", "A33"}; !slices.Equal(got, want) {
		t.Fatalf("year 1999 = %v, want %v", got, want)
	}
}

// expectedAboutOrder: A01 … An ranked by similarity, rating rising with the
// rank, A05 unrated → each group of aboutRatingBucket in reverse, A05 last
// of its group.
func expectedAboutOrder(t *testing.T, n int) []string {
	t.Helper()
	b, err := strconv.Atoi(aboutRatingBucket)
	if err != nil || b < 1 {
		t.Fatalf("aboutRatingBucket = %q", aboutRatingBucket)
	}
	var want []string
	for start := 0; start < n; start += b {
		end := min(start+b, n)
		unrated := false
		for i := end; i > start; i-- {
			if i == 5 {
				unrated = true
				continue
			}
			want = append(want, fmt.Sprintf("A%02d", i))
		}
		if unrated {
			want = append(want, "A05")
		}
	}
	return want
}
