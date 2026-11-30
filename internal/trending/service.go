package trending

import (
	"context"
	"strings"
	"time"

	"lumo-series-svc/internal/models"
	"lumo-series-svc/internal/series"
	"lumo-series-svc/internal/tmdb"
)

type Service struct {
	tmdb     *tmdb.Client
	repo     *Repository
	series   *series.Repository
	generate *series.GenerateService
}

func NewService(tmdbClient *tmdb.Client, repo *Repository, seriesRepo *series.Repository, generate *series.GenerateService) *Service {
	return &Service{tmdb: tmdbClient, repo: repo, series: seriesRepo, generate: generate}
}

func (s *Service) GetTrendingSeries(ctx context.Context) ([]models.TrendingSeries, error) {
	return s.repo.Get10TrendingSeries(ctx)
}

func (s *Service) RemoveTrendingSeries(ctx context.Context) error {
	return s.repo.DeleteAll(ctx)
}

// GenerateTrendingSeries mirrors movies-svc's GenerateTrendingMovies against
// TMDB's /trending/tv/day list — deliberately not one DB transaction (same
// reasoning as the movies version: this makes 10+ sequential TMDB calls that
// can take well over a minute, and each write commits on its own).
//
// The validity checks are the movies ones with the TV field names
// substituted (`name`/`first_air_date` instead of `title`/`release_date`) —
// poster present, aired already, not before 1990, non-zero rating, and a
// YouTube trailer actually resolvable, since without one the homepage hero
// would have nothing to autoplay.
func (s *Service) GenerateTrendingSeries(ctx context.Context) error {
	if err := s.RemoveTrendingSeries(ctx); err != nil {
		return err
	}

	listURL := s.tmdb.URL("/3/trending/tv/day", "")
	body, status, err := s.tmdb.Get(listURL)
	if err != nil {
		return err
	}
	if status != 200 || body == nil {
		return nil
	}

	results := tmdb.Arr(body, "results")
	count := 0

	for _, elem := range results {
		if count >= 10 {
			break
		}

		seriesJSON := tmdb.AsObj(elem)
		if seriesJSON == nil {
			continue
		}

		seriesID := tmdb.Str(seriesJSON, "id")
		title := tmdb.Str(seriesJSON, "name")
		description := tmdb.Str(seriesJSON, "overview")
		releaseDate := tmdb.Str(seriesJSON, "first_air_date")
		backgroundIMG := tmdb.Str(seriesJSON, "backdrop_path")
		posterIMG := tmdb.Str(seriesJSON, "poster_path")
		seriesRating := tmdb.Str(seriesJSON, "vote_average")

		if strings.TrimSpace(posterIMG) == "" {
			continue
		}
		if strings.TrimSpace(releaseDate) == "" {
			continue
		}
		parsed, err := time.Parse("2006-01-02", releaseDate)
		if err != nil {
			continue
		}
		if parsed.After(time.Now()) {
			continue
		}
		if parsed.Year() < 1990 {
			continue
		}
		if seriesRating == "0.0" {
			continue
		}

		trailerURL := s.getTrailerURL(seriesID)
		if strings.TrimSpace(trailerURL) == "" {
			continue
		}

		genres, tagline := s.getGenresAndTagline(seriesID)
		logoURL := s.getLogo(seriesID)

		ts := &models.TrendingSeries{
			SeriesID:         seriesID,
			TmdbID:           seriesID,
			Title:            title,
			ReleaseDate:      &releaseDate,
			BackgroundImgURL: &backgroundIMG,
			PosterImgURL:     posterIMG,
			TmdbRating:       &seriesRating,
			TrailerVideoURL:  trailerURL,
			TrailerURL:       &trailerURL,
			CreatedAt:        time.Now().UTC(),
			SearchTag:        title,
			Genres:           genres,
		}
		if description != "" {
			ts.Description = &description
		}
		if tagline != "" {
			ts.SpecialText = &tagline
		}
		if logoURL != "" {
			ts.LogoURL = &logoURL
		}

		if err := s.saveTrendingSeries(ctx, ts); err != nil {
			return err
		}

		count++
	}

	return nil
}

// saveTrendingSeries mirrors movies-svc's saveTrendingMovie: a trending row
// is only kept for a title that actually exists in this service's own
// catalog, so every hero entry has a real series page to link to. The
// catalog lookup is by tmdb_id (series-svc's own unique key) rather than by
// a reconstructed video URL — series have no single videoURL of their own,
// that lives per-episode.
func (s *Service) saveTrendingSeries(ctx context.Context, ts *models.TrendingSeries) error {
	existing, err := s.repo.FindBySeriesID(ctx, ts.SeriesID)
	if err != nil {
		return err
	}
	if existing != nil {
		return nil
	}

	catalogSeries, err := s.series.FindByTmdbID(ctx, ts.SeriesID)
	if err != nil {
		return err
	}
	if catalogSeries == nil {
		s.generate.SearchForSeriesByID(ctx, ts.SeriesID)
	}

	catalogSeries, err = s.series.FindByTmdbID(ctx, ts.SeriesID)
	if err != nil {
		return err
	}
	if catalogSeries != nil {
		return s.repo.Save(ctx, ts)
	}
	return nil
}

func (s *Service) getGenresAndTagline(seriesID string) (genres, tagline string) {
	body, status, err := s.tmdb.Get(s.tmdb.URL("/3/tv/"+seriesID, "&language=en-US"))
	if err != nil || status != 200 || body == nil {
		return "", ""
	}

	tagline = tmdb.Str(body, "tagline")

	var parts []string
	for _, g := range tmdb.Arr(body, "genres") {
		obj := tmdb.AsObj(g)
		parts = append(parts, tmdb.Str(obj, "name"))
	}
	genres = strings.Join(parts, ", ")
	return genres, tagline
}

func (s *Service) getLogo(seriesID string) string {
	body, status, err := s.tmdb.Get(s.tmdb.URL("/3/tv/"+seriesID+"/images", ""))
	if err != nil || status != 200 || body == nil {
		return ""
	}

	for _, elem := range tmdb.Arr(body, "logos") {
		logo := tmdb.AsObj(elem)
		iso := tmdb.Str(logo, "iso_639_1")
		filePath := tmdb.Str(logo, "file_path")
		if strings.EqualFold(iso, "en") && filePath != "" {
			return "https://image.tmdb.org/t/p/original" + filePath
		}
	}
	return ""
}

func (s *Service) getTrailerURL(seriesID string) string {
	body, status, err := s.tmdb.Get(s.tmdb.URL("/3/tv/"+seriesID+"/videos", "&language=en-US"))
	if err != nil || status != 200 || body == nil {
		return ""
	}

	for _, elem := range tmdb.Arr(body, "results") {
		video := tmdb.AsObj(elem)
		if strings.EqualFold(tmdb.Str(video, "type"), "Trailer") && strings.EqualFold(tmdb.Str(video, "site"), "YouTube") {
			return "https://www.youtube.com/watch?v=" + tmdb.Str(video, "key")
		}
	}
	return ""
}
