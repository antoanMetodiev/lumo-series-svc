// Package series mirrors feather.repositories.SeriesRepository +
// feather.services.SeriesService — same SQL, same business rules, same
// endpoint contracts.
package series

import (
	"context"
	"errors"
	"lumo-series-svc/internal/enrich"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/blocklist"
	"lumo-series-svc/internal/models"
)

var ErrNotFound = errors.New("not found")

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func scanCinemaRecordResponse(row pgx.CollectableRow) (models.CinemaRecordResponse, error) {
	var c models.CinemaRecordResponse
	err := row.Scan(&c.ID, &c.TmdbID, &c.Title, &c.PosterImgURL, &c.ReleaseDate, &c.TmdbRating, &c.Genres, &c.SpecialText, &c.HasBgAudio)
	return c, err
}

// GetThirtySeriesRawData mirrors SeriesRepository.getThirthySeriesRawData.
// The Java native query has no LIMIT/OFFSET in its SQL text and relies on
// Spring Data applying the Pageable as query hints (setFirstResult/
// setMaxResults) at execution time — same effective result as an explicit
// LIMIT/OFFSET here.
func (r *Repository) GetThirtySeriesRawData(ctx context.Context, size, offset int) ([]models.CinemaRecordResponse, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, tmdb_id, title, poster_img_url, release_date, tmdb_rating, genres, special_text, COALESCE(has_bg_audio, false)
		 FROM series ORDER BY created_at DESC LIMIT $1 OFFSET $2`, size, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, scanCinemaRecordResponse)
}

// seriesTitleMatchSQL is the suggestions' title condition ($1 = the search
// text): the English title or a translated one (Bulgarian) contains it,
// case-insensitively. Suggestions used to look at the English title only, so
// typing "Тялото" suggested nothing. A UNION, so each half can use its
// trigram index (idx_series_title_trgm, title_translations_title_trgm — see
// internal/dbindex); the old "… OR tmdb_id IN (subquery)" was a full scan.
const seriesTitleMatchSQL = `id IN (
	SELECT id FROM series WHERE LOWER(title) LIKE LOWER('%' || $1 || '%')
	UNION
	SELECT s.id FROM series s JOIN title_translations t ON t.kind = 'tv' AND t.tmdb_id = s.tmdb_id
	WHERE t.title ILIKE '%' || $1 || '%')`

// seriesSearchMatchSQL is the full search's condition: seriesTitleMatchSQL or
// the search_tag. Same rows as the old OR form (dbindex search test).
const seriesSearchMatchSQL = `id IN (
	SELECT id FROM series WHERE LOWER(title) LIKE LOWER('%' || $1 || '%')
	UNION
	SELECT id FROM series WHERE LOWER(search_tag) LIKE LOWER('%' || $1 || '%')
	UNION
	SELECT s.id FROM series s JOIN title_translations t ON t.kind = 'tv' AND t.tmdb_id = s.tmdb_id
	WHERE t.title ILIKE '%' || $1 || '%')`

// seriesSearchOrderSQL ranks title-search matches ($1 = the search text): a
// title that is exactly the search text first (any case, English or
// translated), then the best rated (tmdb_rating is text: NULLIF+CAST), then
// A–Z. People most likely look for the well-known titles (owner, 2026-12-07).
const seriesSearchOrderSQL = ` ORDER BY
	(LOWER(title) = LOWER($1) OR EXISTS (
		SELECT 1 FROM title_translations tt
		WHERE tt.kind = 'tv' AND tt.tmdb_id = series.tmdb_id AND LOWER(tt.title) = LOWER($1))) DESC,
	CAST(NULLIF(tmdb_rating, '') AS DOUBLE PRECISION) DESC NULLS LAST,
	title ASC, id ASC`

func (r *Repository) FindSeriesCountByTitle(ctx context.Context, title string) (int64, error) {
	var count int64
	err := r.pool.QueryRow(ctx,
		`SELECT count(*) FROM series WHERE `+seriesSearchMatchSQL,
		title).Scan(&count)
	return count, err
}

func (r *Repository) FindByTitleOrSearchTag(ctx context.Context, title string) ([]models.CinemaRecordResponse, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, tmdb_id, title, poster_img_url, release_date, tmdb_rating, genres, special_text, COALESCE(has_bg_audio, false)
		 FROM series WHERE `+seriesSearchMatchSQL+seriesSearchOrderSQL,
		title)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, scanCinemaRecordResponse)
}

func (r *Repository) FindSeriesCountByGenre(ctx context.Context, genre string) (int64, error) {
	var count int64
	err := r.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM series WHERE LOWER(genres) LIKE LOWER('%' || $1 || '%')`, genre).Scan(&count)
	return count, err
}

func (r *Repository) FindByGenreNextTwentySeries(ctx context.Context, genre string, size, offset int) ([]models.CinemaRecordResponse, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, tmdb_id, title, poster_img_url, release_date, tmdb_rating, genres, special_text, COALESCE(has_bg_audio, false)
		 FROM series WHERE LOWER(genres) LIKE LOWER('%' || $1 || '%')
		 ORDER BY created_at DESC LIMIT $2 OFFSET $3`, genre, size, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, scanCinemaRecordResponse)
}

// DiscoverSeries mirrors SeriesRepository.discoverSeries — identical SQL,
// including the tmdb_rating NULLIF+CAST sort trick (it's stored as text).
// network (exact TMDB network name, e.g. "Netflix") keeps only series whose
// title_facts.networks lists it.
func (r *Repository) DiscoverSeries(ctx context.Context, genre, year, actorName, network, sort *string, bgAudio bool, size, offset int, ids []string) ([]models.CinemaRecordResponse, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT s.id, s.tmdb_id, s.title, s.poster_img_url, s.release_date, s.tmdb_rating, s.genres, s.special_text, COALESCE(s.has_bg_audio, false)
		FROM series s
		WHERE ($1::text IS NULL OR LOWER(s.genres) LIKE LOWER('%' || $1 || '%'))
		AND ($2::text IS NULL OR s.release_date LIKE $2 || '%')
		AND ($3::text IS NULL OR EXISTS (
		  SELECT 1 FROM series_actors sa JOIN actors a ON a.id = sa.actor_id
		  WHERE sa.series_id = s.id AND a.name_in_real_life ILIKE '%' || $3 || '%'
		))
		AND ($7::text IS NULL OR EXISTS (
		  SELECT 1 FROM title_facts f
		  WHERE f.kind = 'tv' AND f.tmdb_id = s.tmdb_id AND f.networks ? $7
		))
		AND (NOT $8 OR s.has_bg_audio)
		AND ($9::uuid[] IS NULL OR s.id = ANY($9::uuid[]))
		ORDER BY
		  (array_position($9::uuid[], s.id) - 1) / `+aboutRatingBucket+` ASC NULLS LAST,
		  CASE WHEN $9::uuid[] IS NOT NULL THEN CAST(NULLIF(s.tmdb_rating, '') AS DOUBLE PRECISION) END DESC NULLS LAST,
		  array_position($9::uuid[], s.id) ASC NULLS LAST,
		  CASE WHEN $4 = 'top_rated' THEN CAST(NULLIF(s.tmdb_rating, '') AS DOUBLE PRECISION) END DESC NULLS LAST,
		  CASE WHEN $4 = 'oldest' THEN s.release_date END ASC,
		  CASE WHEN $4 = 'newest' OR $4 IS NULL THEN s.release_date END DESC,
		  s.created_at DESC
		LIMIT $5 OFFSET $6`,
		genre, year, actorName, sort, size, offset, network, bgAudio, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, scanCinemaRecordResponse)
}

// SeriesYears lists the release years that have at least one title, newest
// first — the year filter's options on /series (no empty years). release_date
// is text (YYYY-MM-DD); rows without a usable year are left out.
func (r *Repository) SeriesYears(ctx context.Context) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT LEFT(release_date, 4) AS y FROM series
		WHERE release_date ~ '^[12][0-9]{3}'
		ORDER BY y DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *Repository) DiscoverSeriesCount(ctx context.Context, genre, year, actorName, network *string, bgAudio bool, ids []string) (int64, error) {
	var count int64
	err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM series s
		WHERE ($1::text IS NULL OR LOWER(s.genres) LIKE LOWER('%' || $1 || '%'))
		AND ($2::text IS NULL OR s.release_date LIKE $2 || '%')
		AND ($3::text IS NULL OR EXISTS (
		  SELECT 1 FROM series_actors sa JOIN actors a ON a.id = sa.actor_id
		  WHERE sa.series_id = s.id AND a.name_in_real_life ILIKE '%' || $3 || '%'
		))
		AND ($4::text IS NULL OR EXISTS (
		  SELECT 1 FROM title_facts f
		  WHERE f.kind = 'tv' AND f.tmdb_id = s.tmdb_id AND f.networks ? $4
		))
		AND (NOT $5 OR s.has_bg_audio)
		AND ($6::uuid[] IS NULL OR s.id = ANY($6::uuid[]))`, genre, year, actorName, network, bgAudio, ids).Scan(&count)
	return count, err
}

const seriesColumnsSQL = `SELECT id, title, tmdb_id, poster_img_url, trailer_url, special_text,
	search_tag, genres, description, release_date, tmdb_rating, background_img_url, created_at,
	COALESCE(has_bg_audio, false)
	FROM series`

func scanSeries(row pgx.Row) (models.Series, error) {
	var s models.Series
	err := row.Scan(
		&s.ID, &s.Title, &s.TmdbID, &s.PosterImgURL, &s.TrailerURL, &s.SpecialText,
		&s.SearchTag, &s.Genres, &s.Description, &s.ReleaseDate, &s.TmdbRating, &s.BackgroundImgURL, &s.CreatedAt,
		&s.HasBgAudio,
	)
	return s, err
}

// FindByTmdbID mirrors SeriesRepository.findByTmdbId — a plain (non-Optional)
// native-query method that returns null when nothing matches, which Jackson
// then serializes as a bare `null` JSON body (HTTP 200), not a 404. Both
// /getSeriesByTmdbId/{tmdbId} and /get-series-details route here.
func (r *Repository) FindByTmdbID(ctx context.Context, tmdbID string) (*models.Series, error) {
	row := r.pool.QueryRow(ctx, seriesColumnsSQL+" WHERE tmdb_id = $1", tmdbID)
	s, err := scanSeries(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// FindByID loads a series's own columns by primary key.
func (r *Repository) FindByID(ctx context.Context, id uuid.UUID) (*models.Series, error) {
	row := r.pool.QueryRow(ctx, seriesColumnsSQL+" WHERE id = $1", id)
	s, err := scanSeries(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// FindByTitleAndPoster mirrors SeriesRepository.findByTitleAndPosterImgURL
// — the dedup check saveSeries uses (by title+poster, not tmdb_id, even
// though tmdb_id is also unique — preserved exactly as the Java code has it).
func (r *Repository) FindByTitleAndPoster(ctx context.Context, title, posterImgURL string) (*models.Series, error) {
	row := r.pool.QueryRow(ctx, seriesColumnsSQL+" WHERE title = $1 AND poster_img_url = $2", title, posterImgURL)
	s, err := scanSeries(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

func (r *Repository) Count(ctx context.Context) (int64, error) {
	var count int64
	err := r.pool.QueryRow(ctx, "SELECT count(*) FROM series").Scan(&count)
	return count, err
}

// GetActorLatestSeries mirrors SeriesRepository.getActorLatestSeries.
func (r *Repository) GetActorLatestSeries(ctx context.Context, imdbID string) ([]models.ActorLatestSeries, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT s.id, s.tmdb_id, s.poster_img_url, s.title, s.tmdb_rating
		FROM series s
		JOIN series_actors sa ON sa.series_id = s.id
		JOIN actors a ON sa.actor_id = a.id
		WHERE a.imdb_id = $1`, imdbID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.ActorLatestSeries
	for rows.Next() {
		var a models.ActorLatestSeries
		var tmdbID, tmdbRating *string
		if err := rows.Scan(&a.SeriesID, &tmdbID, &a.PosterURL, &a.Title, &tmdbRating); err != nil {
			return nil, err
		}
		if tmdbID != nil {
			a.TmdbID = *tmdbID
		}
		if tmdbRating != nil {
			a.TmdbRating = *tmdbRating
		}
		a.Type = "SERIES"
		out = append(out, a)
	}
	if out == nil {
		out = []models.ActorLatestSeries{}
	}
	return out, rows.Err()
}

// SearchSeriesMatchingResults is the autocomplete-style search backing
// search-series-matching-results — paginated via limit/offset so callers
// (e.g. the "add titles" search in a playlist) can page through more than
// one screenful of matches instead of being stuck with a hard 5-row cap.
// ORDER BY is required for LIMIT/OFFSET to paginate deterministically —
// without it, Postgres is free to return rows in a different order between
// calls, which would skip or duplicate rows across pages.
func (r *Repository) SearchSeriesMatchingResults(ctx context.Context, searchTitle string, limit, offset int) ([]models.CinemaRecordResponse, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, tmdb_id, title, poster_img_url, release_date, tmdb_rating, genres, special_text, COALESCE(has_bg_audio, false)
		 FROM series WHERE `+seriesTitleMatchSQL+seriesSearchOrderSQL+` LIMIT $2 OFFSET $3`, searchTitle, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, scanCinemaRecordResponse)
}

// LoadCastList mirrors Series.castList (@ManyToMany via series_actors),
// EAGER-loaded in Java — fetched on demand here instead.
func (r *Repository) LoadCastList(ctx context.Context, seriesID uuid.UUID) ([]models.Actor, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT a.id, a.image_url, a.biography, a.facebook_username, a.instagram_username,
			a.twitter_username, a.youtube_channel, a.imdb_id, a.birthday, a.known_for,
			a.place_of_birth, a.gender, a.popularity, a.name_in_real_life
		FROM actors a JOIN series_actors sa ON sa.actor_id = a.id
		WHERE sa.series_id = $1`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Actor
	for rows.Next() {
		var a models.Actor
		if err := rows.Scan(&a.ID, &a.ImageURL, &a.Biography, &a.FacebookUsername, &a.InstagramUsername,
			&a.TwitterUsername, &a.YoutubeChannel, &a.ImdbID, &a.Birthday, &a.KnownFor,
			&a.PlaceOfBirth, &a.Gender, &a.Popularity, &a.NameInRealLife); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if out == nil {
		out = []models.Actor{}
	}
	return out, rows.Err()
}

// LoadImagesList mirrors Series.imagesList.
func (r *Repository) LoadImagesList(ctx context.Context, seriesID uuid.UUID) ([]models.SeriesImage, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, image_type, image_url FROM series_images WHERE series_id = $1`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.SeriesImage
	for rows.Next() {
		var img models.SeriesImage
		if err := rows.Scan(&img.ID, &img.ImageType, &img.ImageURL); err != nil {
			return nil, err
		}
		out = append(out, img)
	}
	if out == nil {
		out = []models.SeriesImage{}
	}
	return out, rows.Err()
}

// LoadAllEpisodes mirrors Series.allEpisodes.
func (r *Repository) LoadAllEpisodes(ctx context.Context, seriesID uuid.UUID) ([]models.Episode, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, video_url, poster_img_url, episode_title, air_date, description,
			runtime, tmdb_rating, season, episode_number, video_urls
		FROM episodes WHERE series_id = $1`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Episode
	for rows.Next() {
		var e models.Episode
		var videoURLsRaw *string
		if err := rows.Scan(&e.ID, &e.VideoURL, &e.PosterImgURL, &e.EpisodeTitle, &e.AirDate, &e.Description,
			&e.Runtime, &e.TmdbRating, &e.Season, &e.EpisodeNumber, &videoURLsRaw); err != nil {
			return nil, err
		}
		e.VideoURLs = decodeStringList(videoURLsRaw)
		out = append(out, e)
	}
	if out == nil {
		out = []models.Episode{}
	}
	return out, rows.Err()
}

// FindEpisodesWithoutSubtitles backs GET /get50episodesWithoutSubtitles: up
// to 50 episodes still awaiting a players check, joined back to their series
// for the tmdb_id/title/year the scraper searches filmizip.com with. Only
// episodes whose series has a tmdb_id are eligible — that's the sole key
// UpdateSubtitlesByEpisode has to save the checked player back with.
func (r *Repository) FindEpisodesWithoutSubtitles(ctx context.Context) ([]models.EpisodeSubtitleCandidate, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT s.tmdb_id, s.title, s.release_date, e.season, e.episode_number,
		       f.original_title, f.original_language
		FROM episodes e
		JOIN series s ON s.id = e.series_id
		LEFT JOIN title_facts f ON f.kind = 'tv' AND f.tmdb_id = s.tmdb_id
		WHERE e.players_checked = false AND s.tmdb_id IS NOT NULL
		ORDER BY s.created_at ASC,
			CAST(NULLIF(e.season, '') AS INTEGER) ASC,
			CAST(NULLIF(e.episode_number, '') AS INTEGER) ASC
		LIMIT 50`)
	if err != nil {
		return nil, err
	}
	return scanEpisodeSubtitleCandidates(rows)
}

// FindRecentEpisodesForSubtitleRecheck backs GET
// /get-recent-episodes-for-subtitle-recheck: every episode with an air_date
// between since and until (inclusive, both "YYYY-MM-DD") of a series with a
// tmdb_id, whether or not it's already been checked — grouped by series,
// each series' episodes in order, one row per episode. Keyed on the episode's own air date, not
// the series', so new seasons of long-running shows are included. Fresh
// episodes often aren't on the subtitle sites yet the first time the scraper
// looks, and once players_checked is true FindEpisodesWithoutSubtitles never
// hands them out again — this is the scraper's only way back to them. Which
// of these already have a subtitle lives in the scraper's own database, so
// filtering those is left to it. air_date is TMDB's "YYYY-MM-DD" (see
// generate.go), so plain text comparison orders it correctly.
func (r *Repository) FindRecentEpisodesForSubtitleRecheck(ctx context.Context, since, until string) ([]models.EpisodeSubtitleCandidate, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT ON (s.tmdb_id, CAST(NULLIF(e.season, '') AS INTEGER), CAST(NULLIF(e.episode_number, '') AS INTEGER))
		       s.tmdb_id, s.title, s.release_date, e.season, e.episode_number,
		       f.original_title, f.original_language
		FROM episodes e
		JOIN series s ON s.id = e.series_id
		LEFT JOIN title_facts f ON f.kind = 'tv' AND f.tmdb_id = s.tmdb_id
		WHERE s.tmdb_id IS NOT NULL
		  AND e.air_date >= $1 AND e.air_date <= $2
		  AND length(e.air_date) >= 10
		  AND NULLIF(e.season, '') IS NOT NULL AND NULLIF(e.episode_number, '') IS NOT NULL
		ORDER BY s.tmdb_id,
			CAST(NULLIF(e.season, '') AS INTEGER),
			CAST(NULLIF(e.episode_number, '') AS INTEGER),
			s.created_at
		LIMIT 3000`, since, until)
	if err != nil {
		return nil, err
	}
	return scanEpisodeSubtitleCandidates(rows)
}

// FindEpisodesForSubtitleBackfill backs GET /get-episodes-for-subtitle-backfill:
// every episode of the next seriesLimit series by tmdb_id (text order) after
// the given one — "" for the first page; pass the last row's TmdbID next.
// Paging by series rather than by episode keeps each series (and so each
// season page the scraper opens) in one response. A series without episodes
// — or, with a provider, without episodes that provider hasn't checked yet
// (subtitle_checked_by, see MarkEpisodesSubtitleChecked) — still yields one
// row with empty Season/EpisodeNumber, so the cursor can move past it.
// Which episodes already have a subtitle lives in the scraper's own
// database, so filtering those is left to it.
// checkedBy (may be empty) keeps only episodes every one of those providers
// has already checked.
func (r *Repository) FindEpisodesForSubtitleBackfill(ctx context.Context, after string, seriesLimit int, provider string, checkedBy []string) ([]models.EpisodeSubtitleCandidate, error) {
	if checkedBy == nil {
		checkedBy = []string{}
	}
	rows, err := r.pool.Query(ctx, `
		WITH next_series AS (
			SELECT DISTINCT ON (tmdb_id) id, tmdb_id, title, release_date
			FROM series
			WHERE tmdb_id IS NOT NULL AND tmdb_id > $1
			ORDER BY tmdb_id, created_at
			LIMIT $2
		)
		SELECT ns.tmdb_id, ns.title, ns.release_date,
		       COALESCE(e.season, ''), COALESCE(e.episode_number, ''),
		       f.original_title, f.original_language
		FROM next_series ns
		LEFT JOIN episodes e ON e.series_id = ns.id
			AND ($3 = '' OR NOT ($3 = ANY(e.subtitle_checked_by)))
			AND e.subtitle_checked_by @> $4::text[]
		LEFT JOIN title_facts f ON f.kind = 'tv' AND f.tmdb_id = ns.tmdb_id
		ORDER BY ns.tmdb_id,
			CAST(NULLIF(e.season, '') AS INTEGER) ASC,
			CAST(NULLIF(e.episode_number, '') AS INTEGER) ASC`, after, seriesLimit, provider, checkedBy)
	if err != nil {
		return nil, err
	}
	return scanEpisodeSubtitleCandidates(rows)
}

// FindNewestEpisodesForSubtitleFallback backs
// GET /get-newest-episodes-for-subtitle-fallback (cloud-series-subtitles-generators):
// one page of already-aired episodes, newest air_date first, that every
// provider in checkedBy has already checked (the scrapers, which found
// nothing) and that provider hasn't checked yet — except episodes aired on
// or after recheckSince ("" = none), returned even when provider already
// checked them, since Bulgarian subtitles for new episodes appear late.
// Keyset-paginated on (air_date, tmdb_id, season, episode) descending: pass
// the last row's values as before*, beforeID "" for the first page.
// Episodes with a non-numeric season/episode number are left out.
func (r *Repository) FindNewestEpisodesForSubtitleFallback(ctx context.Context, provider string, checkedBy []string, recheckSince, beforeDate, beforeID string, beforeSeason, beforeEpisode, limit int) ([]models.NewestEpisodeCandidate, error) {
	if checkedBy == nil {
		checkedBy = []string{}
	}
	rows, err := r.pool.Query(ctx, `
		SELECT t.tmdb_id, t.title, t.release_date, t.season, t.episode_number, t.air_date,
		       f.original_title, f.original_language
		FROM (
			SELECT DISTINCT ON (s.tmdb_id, e.season::int, e.episode_number::int)
			       s.tmdb_id, s.title, s.release_date,
			       e.season::int AS season, e.episode_number::int AS episode_number,
			       COALESCE(e.air_date, '') AS air_date
			FROM episodes e
			JOIN series s ON s.id = e.series_id
			WHERE s.tmdb_id IS NOT NULL
			  AND e.season ~ '^[0-9]+$' AND e.episode_number ~ '^[0-9]+$'
			  AND COALESCE(e.air_date, '') <= to_char(CURRENT_DATE, 'YYYY-MM-DD')
			  AND e.subtitle_checked_by @> $2::text[]
			  AND ($1 = ''
			       OR NOT ($1 = ANY(e.subtitle_checked_by))
			       OR ($3 <> '' AND COALESCE(e.air_date, '') >= $3))
			ORDER BY s.tmdb_id, e.season::int, e.episode_number::int, s.created_at
		) t
		LEFT JOIN title_facts f ON f.kind = 'tv' AND f.tmdb_id = t.tmdb_id
		WHERE $5 = '' OR (t.air_date, t.tmdb_id, t.season, t.episode_number) < ($4, $5, $6::int, $7::int)
		ORDER BY t.air_date DESC, t.tmdb_id DESC, t.season DESC, t.episode_number DESC
		LIMIT $8`, provider, checkedBy, recheckSince, beforeDate, beforeID, beforeSeason, beforeEpisode, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []models.NewestEpisodeCandidate{}
	for rows.Next() {
		var c models.NewestEpisodeCandidate
		var releaseDate *string
		if err := rows.Scan(&c.TmdbID, &c.Title, &releaseDate, &c.Season, &c.EpisodeNumber, &c.AirDate,
			&c.OriginalTitle, &c.OriginalLanguage); err != nil {
			return nil, err
		}
		if releaseDate != nil && len(*releaseDate) >= 4 {
			c.Year = (*releaseDate)[:4]
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// scanEpisodeSubtitleCandidates reads (tmdb_id, title, release_date, season,
// episode_number, original_title, original_language) rows. Year is
// release_date's first 4 characters, "" when it's missing.
func scanEpisodeSubtitleCandidates(rows pgx.Rows) ([]models.EpisodeSubtitleCandidate, error) {
	defer rows.Close()

	out := []models.EpisodeSubtitleCandidate{}
	for rows.Next() {
		var c models.EpisodeSubtitleCandidate
		var releaseDate *string
		if err := rows.Scan(&c.TmdbID, &c.Title, &releaseDate, &c.Season, &c.EpisodeNumber,
			&c.OriginalTitle, &c.OriginalLanguage); err != nil {
			return nil, err
		}
		if releaseDate != nil && len(*releaseDate) >= 4 {
			c.Year = (*releaseDate)[:4]
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MarkEpisodesSubtitleChecked backs POST /mark-subtitle-checked: records
// that a subtitle provider has looked these episodes of one series up
// (found a subtitle or not), so the backfill doesn't hand them to that
// provider again. seasons[i]/episodes[i] form one episode. Idempotent.
// Returns how many episode rows matched.
func (r *Repository) MarkEpisodesSubtitleChecked(ctx context.Context, tmdbID, provider string, seasons, episodes []int32) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		UPDATE episodes e
		SET subtitle_checked_by = CASE
			WHEN $2 = ANY(e.subtitle_checked_by) THEN e.subtitle_checked_by
			ELSE array_append(e.subtitle_checked_by, $2)
		END
		FROM series s, unnest($3::int[], $4::int[]) AS w(season, episode_number)
		WHERE e.series_id = s.id AND s.tmdb_id = $1
		  AND CAST(NULLIF(e.season, '') AS INTEGER) = w.season
		  AND CAST(NULLIF(e.episode_number, '') AS INTEGER) = w.episode_number`,
		tmdbID, provider, seasons, episodes)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// UpdateSubtitlesByEpisode backs POST /add-subtitles: looks the episode up
// by its series' tmdb_id plus season+episode_number and saves the
// players-checked flag onto it in one statement. The bool return reports whether a
// row actually matched, so the handler can tell "saved" from "no such
// episode" apart.
func (r *Repository) UpdateSubtitlesByEpisode(ctx context.Context, tmdbID, season, episodeNumber string, playersChecked bool) (bool, error) {
	tag, err := r.pool.Exec(ctx, `
		UPDATE episodes e SET players_checked = $4
		FROM series s
		WHERE e.series_id = s.id AND s.tmdb_id = $1 AND e.season = $2 AND e.episode_number = $3`,
		tmdbID, season, episodeNumber, playersChecked)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// LoadSeriesComments mirrors Series.seriesComments (used only inside the
// full Series JSON returned by /get-series-details).
func (r *Repository) LoadSeriesComments(ctx context.Context, seriesID uuid.UUID) ([]models.SeriesComment, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, comment_text, author_username, author_full_name, author_img_url, author_id, rating, created_at
		FROM series_comments WHERE series_id = $1 ORDER BY created_at DESC`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanComments(rows)
}

// decodeStringList mirrors StringListConverter.convertToEntityAttribute:
// "{}" or NULL -> empty list, otherwise a "{a,b,c}" string split on commas
// (no escaping — matches the Java converter's own limitation exactly).
func decodeStringList(raw *string) []string {
	if raw == nil || *raw == "" || *raw == "{}" {
		return []string{}
	}
	cleaned := strings.NewReplacer("{", "", "}", "").Replace(*raw)
	if cleaned == "" {
		return []string{}
	}
	return strings.Split(cleaned, ",")
}

// InsertSeries mirrors SeriesGenerateService.saveSeries + Series.addAllImages
// / addAllEpisodes: one series row, its images, its episodes, and the
// series_actors links to already-managed actor ids. Runs in a transaction
// since it's several statements that must land together.
func (r *Repository) InsertSeries(ctx context.Context, s *models.Series, castActorIDs []uuid.UUID) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if s.ID == uuid.Nil {
		s.ID = uuid.New()
	}

	// Taken down on a copyright request (internal/series/takedown.go): never again.
	if s.TmdbID != nil {
		blocked, err := blocklist.IsBlocked(ctx, tx, *s.TmdbID)
		if err != nil {
			return err
		}
		if blocked {
			return blocklist.ErrBlocked
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO series (id, title, tmdb_id, poster_img_url, trailer_url, special_text,
			search_tag, genres, description, release_date, tmdb_rating, background_img_url, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		s.ID, s.Title, s.TmdbID, s.PosterImgURL, s.TrailerURL, s.SpecialText,
		s.SearchTag, s.Genres, s.Description, s.ReleaseDate, s.TmdbRating, s.BackgroundImgURL, s.CreatedAt,
	)
	if err != nil {
		return err
	}

	for _, img := range s.ImagesList {
		if img.ID == uuid.Nil {
			img.ID = uuid.New()
		}
		if _, err = tx.Exec(ctx,
			`INSERT INTO series_images (id, image_type, image_url, series_id) VALUES ($1,$2,$3,$4)`,
			img.ID, img.ImageType, img.ImageURL, s.ID); err != nil {
			return err
		}
	}

	for _, ep := range s.AllEpisodes {
		if ep.ID == uuid.Nil {
			ep.ID = uuid.New()
		}
		if _, err = tx.Exec(ctx, `
			INSERT INTO episodes (id, video_url, poster_img_url, episode_title, air_date, description,
				runtime, tmdb_rating, season, episode_number, video_urls, series_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
			ep.ID, ep.VideoURL, ep.PosterImgURL, ep.EpisodeTitle, ep.AirDate, ep.Description,
			ep.Runtime, ep.TmdbRating, ep.Season, ep.EpisodeNumber, encodeStringList(ep.VideoURLs), s.ID); err != nil {
			return err
		}
	}

	for _, actorID := range castActorIDs {
		if _, err = tx.Exec(ctx,
			`INSERT INTO series_actors (series_id, actor_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`,
			s.ID, actorID); err != nil {
			return err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// Translations, artwork and facts for the new title — in the background
	// (internal/enrich); the sync in tools/translations-backfill catches misses.
	if s.TmdbID != nil {
		enrich.Title(r.pool, "tv", *s.TmdbID)
	}
	return nil
}

// encodeStringList mirrors StringListConverter.convertToDatabaseColumn.
func encodeStringList(list []string) string {
	if len(list) == 0 {
		return "{}"
	}
	return "{" + strings.Join(list, ",") + "}"
}

// DeleteByID mirrors SeriesRepository.deleteById + flush(), as used by
// checkForNewEpisodes. Hibernate's deleteById() loads the managed entity
// first, so removing it cascades (cascade=ALL, orphanRemoval=true) to
// episodes/images/comments at the ORM level — explicitly deleting the same
// child rows here first, in FK-safe order, gets the identical end result
// without assuming the DB's own FK constraints happen to have ON DELETE
// CASCADE configured (uncertain from the Java side alone).
func (r *Repository) DeleteByID(ctx context.Context, id uuid.UUID) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err = tx.Exec(ctx, `DELETE FROM series_comment_reactions WHERE comment_id IN
		(SELECT id FROM series_comments WHERE series_id = $1)`, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM series_comments WHERE series_id = $1", id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM episodes WHERE series_id = $1", id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM series_images WHERE series_id = $1", id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM series_actors WHERE series_id = $1", id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM series WHERE id = $1", id); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// SetBgAudioSeries backs POST /set-bg-audio-series: has_bg_audio becomes
// true for exactly these TMDB ids (series with at least one episode that
// has a Bulgarian dub) and false for every other series. Returns how many
// series are flagged now.
func (r *Repository) SetBgAudioSeries(ctx context.Context, tmdbIDs []string) (int64, error) {
	if _, err := r.pool.Exec(ctx, `
		UPDATE series
		SET has_bg_audio = COALESCE(tmdb_id = ANY($1::text[]), false)
		WHERE has_bg_audio IS DISTINCT FROM COALESCE(tmdb_id = ANY($1::text[]), false)`, tmdbIDs); err != nil {
		return 0, err
	}
	var count int64
	err := r.pool.QueryRow(ctx, "SELECT count(*) FROM series WHERE has_bg_audio").Scan(&count)
	return count, err
}
