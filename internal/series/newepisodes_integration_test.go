package series

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"lumo-series-svc/internal/models"
)

// The repository half of the automatic new-episodes check, on a throwaway
// Postgres (see search_integration_test.go for how to run it).
func TestAddMissingEpisodes_Integration(t *testing.T) {
	pool := searchPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS episodes;
		CREATE TABLE episodes (id uuid PRIMARY KEY, series_id uuid NOT NULL REFERENCES series(id),
			video_url text, poster_img_url text, episode_title text, air_date varchar(255), description text,
			runtime text, tmdb_rating text, season varchar(255), episode_number varchar(255), video_urls text,
			players_checked boolean NOT NULL DEFAULT false)`); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(pool)
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM series WHERE tmdb_id = '1399'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO episodes (id, series_id, season, episode_number, video_url, players_checked)
		VALUES (gen_random_uuid(), $1, '1', '1', 'v', true), (gen_random_uuid(), $1, '1', 'x', 'v', true)`, id); err != nil {
		t.Fatal(err)
	}

	have, err := repo.EpisodeKeys(ctx, id)
	if err != nil || len(have) != 1 || !have[EpisodeKey{1, 1}] {
		t.Fatalf("EpisodeKeys = %v, %v; want only S1E1 (a non-number is ignored)", have, err)
	}

	// S1E1 is already there (and keeps its players/subtitles), S1E2 and S2E1 are new.
	n, err := repo.AddMissingEpisodes(ctx, id, []models.Episode{ep(1, 1), ep(1, 2), ep(2, 1)})
	if err != nil || n != 2 {
		t.Fatalf("AddMissingEpisodes = %d, %v; want 2", n, err)
	}
	if n, _ := repo.AddMissingEpisodes(ctx, id, []models.Episode{ep(1, 2), ep(2, 1)}); n != 0 {
		t.Fatalf("second time added %d, want 0", n)
	}
	var checked bool
	if err := pool.QueryRow(ctx, `SELECT players_checked FROM episodes WHERE series_id = $1 AND season = '1' AND episode_number = '1'`, id).Scan(&checked); err != nil || !checked {
		t.Fatalf("the existing episode was touched: %v %v", checked, err)
	}

	// A series deleted meanwhile (the button) gets nothing, and no error.
	if n, err := repo.AddMissingEpisodes(ctx, uuid.New(), []models.Episode{ep(1, 1)}); err != nil || n != 0 {
		t.Fatalf("deleted series: %d, %v", n, err)
	}

	list, err := repo.SeriesForEpisodeCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.TmdbID == "" {
			t.Fatalf("a series without a tmdb id was listed: %+v", s)
		}
	}
	if len(list) != 9 {
		t.Fatalf("listed %d series, want the 9 with a tmdb id", len(list))
	}
}
