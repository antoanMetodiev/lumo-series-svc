package series

import (
	"context"
	"testing"
)

// Search by description: internal/semantic ranks the series, DiscoverSeries
// keeps only the ranked ones, in that order, under the other filters.
func TestDiscoverSeries_IdsFilterKeepsRelevanceOrder(t *testing.T) {
	pool := searchPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS title_facts (kind text, tmdb_id text, networks jsonb);
		CREATE TABLE IF NOT EXISTS series_actors (series_id uuid, actor_id uuid)`); err != nil {
		t.Fatal(err)
	}
	id := func(title string) string {
		var v string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM series WHERE title = $1`, title).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	repo := NewRepository(pool)
	ranked := []string{id("Trinity"), id("Bad Monkey"), id("The Body")}

	got, err := repo.DiscoverSeries(ctx, nil, nil, nil, nil, nil, false, 2, 0, ranked)
	if err != nil {
		t.Fatalf("DiscoverSeries(ids) error = %v", err)
	}
	if len(got) != 2 || got[0].Title != "Trinity" || got[1].Title != "Bad Monkey" {
		t.Fatalf("page 1 = %+v, want [Trinity, Bad Monkey]", got)
	}
	if got, _ := repo.DiscoverSeries(ctx, nil, nil, nil, nil, nil, false, 2, 2, ranked); len(got) != 1 || got[0].Title != "The Body" {
		t.Fatalf("page 2 = %+v, want [The Body]", got)
	}
	count, err := repo.DiscoverSeriesCount(ctx, nil, nil, nil, nil, false, ranked)
	if err != nil || count != 3 {
		t.Fatalf("DiscoverSeriesCount(ids) = %d, %v; want 3", count, err)
	}
	if n, _ := repo.DiscoverSeriesCount(ctx, nil, nil, nil, nil, false, []string{}); n != 0 {
		t.Fatalf("empty ranking counted %d, want 0", n)
	}
	if n, _ := repo.DiscoverSeriesCount(ctx, nil, nil, nil, nil, false, nil); n != 10 {
		t.Fatalf("no ranking counted %d, want all 10", n)
	}
}
