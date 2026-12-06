package series

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lumo-series-svc/internal/models"
)

// SeriesForEpisodeCheck: every series with a TMDB id, oldest first.
func (r *Repository) SeriesForEpisodeCheck(ctx context.Context) ([]CatalogSeries, error) {
	rows, err := r.pool.Query(ctx, `SELECT id, tmdb_id, title FROM series
		WHERE NULLIF(tmdb_id, '') IS NOT NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogSeries, error) {
		var s CatalogSeries
		err := row.Scan(&s.ID, &s.TmdbID, &s.Title)
		return s, err
	})
}

// EpisodeKeys: the (season, episode) pairs a series has.
func (r *Repository) EpisodeKeys(ctx context.Context, seriesID uuid.UUID) (map[EpisodeKey]bool, error) {
	rows, err := r.pool.Query(ctx, `SELECT COALESCE(season, ''), COALESCE(episode_number, '') FROM episodes WHERE series_id = $1`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[EpisodeKey]bool{}
	for rows.Next() {
		var season, number string
		if err := rows.Scan(&season, &number); err != nil {
			return nil, err
		}
		s, err1 := strconv.Atoi(strings.TrimSpace(season))
		e, err2 := strconv.Atoi(strings.TrimSpace(number))
		if err1 == nil && err2 == nil {
			out[EpisodeKey{s, e}] = true
		}
	}
	return out, rows.Err()
}

// AddMissingEpisodes inserts the episodes the series doesn't have yet (same
// season and number = already there) in one transaction; how many it added.
// Nothing is inserted if the series was deleted meanwhile (e.g. by the
// "Check for new episodes" button, which re-adds it).
func (r *Repository) AddMissingEpisodes(ctx context.Context, seriesID uuid.UUID, eps []models.Episode) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// The series row is locked so the button cannot delete it halfway.
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM series WHERE id = $1 FOR SHARE)`, seriesID).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	added := 0
	for _, ep := range eps {
		var have bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM episodes WHERE series_id = $1 AND season = $2 AND episode_number = $3)`,
			seriesID, ep.Season, ep.EpisodeNumber).Scan(&have); err != nil {
			return 0, err
		}
		if have {
			continue
		}
		if ep.ID == uuid.Nil {
			ep.ID = uuid.New()
		}
		// Same statement as InsertSeries.
		if _, err := tx.Exec(ctx, `
			INSERT INTO episodes (id, video_url, poster_img_url, episode_title, air_date, description,
				runtime, tmdb_rating, season, episode_number, video_urls, series_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
			ep.ID, ep.VideoURL, ep.PosterImgURL, ep.EpisodeTitle, ep.AirDate, ep.Description,
			ep.Runtime, ep.TmdbRating, ep.Season, ep.EpisodeNumber, encodeStringList(ep.VideoURLs), seriesID); err != nil {
			return 0, err
		}
		added++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return added, nil
}
