// Package trending is the series counterpart of lumo-movies-svc's own
// internal/trending package — same three endpoints, same rolling-snapshot
// semantics, over a `trending_series` table instead of `trending_movies`.
// No Java original: movies-svc's TrendingMoviesRepository/Service/Controller
// were the template, and this follows them method for method so the two
// stay comparable.
package trending

import (
	"context"
	"errors"
	"lumo-series-svc/internal/enrich"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/blocklist"
	"lumo-series-svc/internal/models"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// No `version` column, matching this service's own Series entity (movies-svc
// carries one because its Java original had @Version; series-svc never did).
const trendingColumns = `id, title, poster_img_url, special_text, trailer_url,
	search_tag, genres, description, release_date, tmdb_rating, background_img_url, created_at,
	series_id, trailer_video_url, logo_url`

func scanTrending(row pgx.CollectableRow) (models.TrendingSeries, error) {
	var t models.TrendingSeries
	err := row.Scan(
		&t.ID, &t.Title, &t.PosterImgURL, &t.SpecialText, &t.TrailerURL,
		&t.SearchTag, &t.Genres, &t.Description, &t.ReleaseDate, &t.TmdbRating, &t.BackgroundImgURL, &t.CreatedAt,
		&t.SeriesID, &t.TrailerVideoURL, &t.LogoURL,
	)
	// TmdbID is not its own column — it's the same TMDB tv id as SeriesID,
	// exposed under both names so the frontend's shared getMovieId() helper
	// (which prefers tmdbId) resolves a trending series the same way it
	// resolves a catalog one.
	t.TmdbID = t.SeriesID
	return t, err
}

// Get10TrendingSeries mirrors movies-svc's Get10TrendingMovies — the
// endpoint returns everything the table holds (capped at 10, which is what
// GenerateTrendingSeries writes); the homepage picks how many of those it
// actually shows.
func (r *Repository) Get10TrendingSeries(ctx context.Context) ([]models.TrendingSeries, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+trendingColumns+" FROM trending_series ORDER BY created_at DESC LIMIT 10")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list, err := pgx.CollectRows(rows, scanTrending)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []models.TrendingSeries{}
	}
	return list, nil
}

func (r *Repository) FindBySeriesID(ctx context.Context, seriesID string) (*models.TrendingSeries, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+trendingColumns+" FROM trending_series WHERE series_id = $1", seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	t, err := pgx.CollectExactlyOneRow(rows, scanTrending)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &t, nil
}

func (r *Repository) Save(ctx context.Context, t *models.TrendingSeries) error {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	// A series taken down on a copyright request stays out of the trending rows too.
	if blocked, err := blocklist.IsBlocked(ctx, r.pool, t.SeriesID); err != nil || blocked {
		return err
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trending_series (id, title, poster_img_url, special_text, trailer_url,
			search_tag, genres, description, release_date, tmdb_rating, background_img_url, created_at,
			series_id, trailer_video_url, logo_url)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		t.ID, t.Title, t.PosterImgURL, t.SpecialText, t.TrailerURL,
		t.SearchTag, t.Genres, t.Description, t.ReleaseDate, t.TmdbRating, t.BackgroundImgURL, t.CreatedAt,
		t.SeriesID, t.TrailerVideoURL, t.LogoURL)
	if err != nil {
		return err
	}
	// Translations, artwork and facts for the new title — in the background
	// (internal/enrich); the sync in tools/translations-backfill catches misses.
	enrich.Title(r.pool, "tv", t.SeriesID)
	return nil
}

func (r *Repository) DeleteAll(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, "DELETE FROM trending_series")
	return err
}
