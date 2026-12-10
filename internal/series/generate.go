package series

import (
	"context"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"lumo-series-svc/internal/actors"
	"lumo-series-svc/internal/errtrack"
	"lumo-series-svc/internal/models"
	"lumo-series-svc/internal/tmdb"
)

// GenerateService mirrors the TMDB-facing half of SeriesService (search,
// image/season/episode extraction, cast resolution, save) + UtilMethods.
type GenerateService struct {
	tmdb       *tmdb.Client
	repo       *Repository
	actorsRepo *actors.Repository

	// Test seams for AddSeriesByActor (byactor.go); nil in production.
	existsByTmdbID func(ctx context.Context, tmdbID string) bool
	addByID        func(ctx context.Context, tmdbID string)
}

func NewGenerateService(tmdbClient *tmdb.Client, repo *Repository, actorsRepo *actors.Repository) *GenerateService {
	return &GenerateService{tmdb: tmdbClient, repo: repo, actorsRepo: actorsRepo}
}

// SearchForSeries mirrors SeriesService.searchForSeries.
func (g *GenerateService) SearchForSeries(ctx context.Context, seriesName string) {
	if strings.TrimSpace(seriesName) == "" {
		return
	}

	searchURL := g.tmdb.URL("/3/search/tv", "&query="+url.QueryEscape(seriesName))
	body, status, err := g.tmdb.Get(searchURL)
	if err != nil {
		log.Printf("searchForSeries(%q): %v", seriesName, err)
		return
	}
	if status != 200 || body == nil {
		return
	}

	for _, elem := range tmdb.Arr(body, "results") {
		seriesJSON := tmdb.AsObj(elem)
		if seriesJSON == nil {
			continue
		}
		g.processOneSeries(ctx, seriesJSON, seriesName)
	}
}

// SearchForSeriesByID pulls one specific TMDB tv id into the catalog,
// mirroring movies-svc's GenerateService.SearchForMovieByID. Unlike
// SearchForSeries (which walks a /search/tv result list), /3/tv/{id}
// returns a single object, so it goes straight to processOneSeries. Used by
// internal/trending when a trending title isn't in the catalog yet.
func (g *GenerateService) SearchForSeriesByID(ctx context.Context, seriesID string) {
	if strings.TrimSpace(seriesID) == "" {
		return
	}

	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/tv/"+seriesID, ""))
	if err != nil {
		log.Printf("searchForSeriesById(%q): %v", seriesID, err)
		return
	}
	if status != 200 || body == nil {
		return
	}

	// searchTag is the title itself here — there's no user-typed search term
	// to attribute this to, same as the movies-svc path.
	g.processOneSeries(ctx, body, tmdb.Str(body, "name"))
}

func (g *GenerateService) processOneSeries(ctx context.Context, seriesJSON map[string]any, searchTag string) {
	seriesID := tmdb.Str(seriesJSON, "id")
	title := tmdb.Str(seriesJSON, "name")
	description := tmdb.Str(seriesJSON, "overview")
	releaseDate := tmdb.Str(seriesJSON, "first_air_date")
	backgroundIMG := tmdb.Str(seriesJSON, "backdrop_path")
	posterIMG := tmdb.Str(seriesJSON, "poster_path")
	seriesRating := tmdb.Str(seriesJSON, "vote_average")

	if strings.TrimSpace(posterIMG) == "" {
		return
	}
	if strings.TrimSpace(releaseDate) == "" {
		return
	}
	parsedDate, err := time.Parse("2006-01-02", releaseDate)
	if err != nil {
		return
	}
	if parsedDate.After(time.Now()) {
		return
	}
	if parsedDate.Year() < 1990 {
		return
	}
	if seriesRating == "0.0" {
		return
	}

	trailerURL := g.getTrailerFromAPI(seriesID)

	castURL := g.tmdb.URL("/3/tv/"+seriesID+"/credits", "")

	// Same three concurrent TMDB calls as the Java code's three
	// CompletableFutures, joined before deciding whether to keep the series.
	var wg sync.WaitGroup
	var castActors []models.Actor
	var castOK bool
	var images []models.SeriesImage
	var imagesOK bool
	series := &models.Series{}
	var seasonsOK bool

	wg.Add(3)
	go func() { defer wg.Done(); castActors, castOK = g.extractActors(castURL) }()
	go func() { defer wg.Done(); images, imagesOK = g.extractImages(seriesID) }()
	go func() { defer wg.Done(); seasonsOK = g.extractSeasons(seriesID, series) }()
	wg.Wait()

	// No cast on TMDB is fine (Black Mirror, Flow): the details page says so.
	// Only a failed credits call skips the series, so it isn't saved without
	// the cast it really has.
	if !castOK {
		log.Printf("processOneSeries: skipping %q (tmdbId=%s): TMDB credits unavailable", title, seriesID)
		return
	}
	if !imagesOK {
		return
	}
	if !seasonsOK {
		return
	}
	g.addAllCast(ctx, castActors, series)

	series.Title = title
	if description != "" {
		series.Description = &description
	}
	series.ReleaseDate = &releaseDate
	series.BackgroundImgURL = &backgroundIMG
	series.PosterImgURL = posterIMG
	series.TmdbRating = &seriesRating
	series.SearchTag = searchTag
	if trailerURL != "" {
		series.TrailerURL = &trailerURL
	}
	series.TmdbID = &seriesID
	series.CreatedAt = time.Now().UTC()
	series.ImagesList = images

	g.saveSeries(ctx, title, posterIMG, series)
}

func (g *GenerateService) getTrailerFromAPI(seriesID string) string {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/tv/"+seriesID+"/videos", ""))
	if err != nil || status != 200 || body == nil {
		return ""
	}

	for _, v := range tmdb.Arr(body, "results") {
		video := tmdb.AsObj(v)
		if strings.EqualFold(tmdb.Str(video, "type"), "Trailer") && strings.EqualFold(tmdb.Str(video, "site"), "YouTube") {
			return "https://www.youtube.com/watch?v=" + tmdb.Str(video, "key")
		}
	}
	return ""
}

// extractImages mirrors SeriesService.extractImagesAsync. ok=false means
// "TMDB has no backdrop for it" (skip this series). Until 2026-12-06 the
// rule was 8 images (backdrops + posters), which turned away small series
// such as The Purple Network (230720: 4 backdrops + 3 posters); the owner
// asked for one backdrop. ok=true with a non-200/error response means
// "couldn't check, don't skip" — same asymmetry as the Java code.
// minBackdrops: a series needs at least this many TMDB backdrops to be added.
const minBackdrops = 1

func (g *GenerateService) extractImages(seriesID string) ([]models.SeriesImage, bool) {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/tv/"+seriesID+"/images", ""))
	if err != nil || status != 200 || body == nil {
		return nil, true
	}

	backdrops := g.extractDetailsImages(tmdb.Arr(body, "backdrops"), models.ImageTypeBackdrop, 29)
	posters := g.extractDetailsImages(tmdb.Arr(body, "posters"), models.ImageTypePoster, 8)
	all := append(backdrops, posters...)

	if len(backdrops) < minBackdrops {
		return nil, false
	}
	return all, true
}

func (g *GenerateService) extractDetailsImages(arr []any, imageType models.ImageType, limit int) []models.SeriesImage {
	if arr == nil {
		return []models.SeriesImage{}
	}

	var out []models.SeriesImage
	for i, elem := range arr {
		obj := tmdb.AsObj(elem)
		if obj == nil {
			continue
		}
		filePath, _ := obj["file_path"].(string)
		out = append(out, models.SeriesImage{ImageType: imageType, ImageURL: filePath})
		if i == limit {
			break
		}
	}
	return out
}

// extractSeasons mirrors SeriesService.extractSeasonsAsync: builds the
// genres string, then swaps its trailing comma for a period — replicated
// exactly (StringBuilder.setCharAt(len-1, '.') on "A,B,C," -> "A,B,C.") —
// then walks every season sequentially (each extractSeasonDetails call is a
// blocking .join() in the Java code, not concurrent across seasons) adding
// episodes as it goes. Always returns true, same as the original (there's
// no failure path that returns false here).
func (g *GenerateService) extractSeasons(seriesID string, series *models.Series) bool {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/tv/"+seriesID, ""))
	if err != nil || status != 200 || body == nil {
		return true
	}

	var sb strings.Builder
	for _, genreElem := range tmdb.Arr(body, "genres") {
		obj := tmdb.AsObj(genreElem)
		sb.WriteString(tmdb.Str(obj, "name"))
		sb.WriteString(",")
	}
	genres := sb.String()
	if len(genres) > 1 {
		genres = genres[:len(genres)-1] + "."
	}
	series.Genres = genres

	for _, seasonElem := range tmdb.Arr(body, "seasons") {
		seasonObj := tmdb.AsObj(seasonElem)
		airDate := tmdb.Str(seasonObj, "air_date")
		seasonNumber := tmdb.Str(seasonObj, "season_number")

		if strings.TrimSpace(airDate) == "" {
			continue
		}
		parsed, err := time.Parse("2006-01-02", airDate)
		if err == nil && parsed.After(time.Now()) {
			continue
		}
		if seasonNumber == "0" {
			continue
		}

		g.extractSeasonDetails(seriesID, seasonNumber, series)
	}

	return true
}

// extractSeasonDetails mirrors SeriesService.extractSeasonDetails.
func (g *GenerateService) extractSeasonDetails(seriesID, seasonNumber string, series *models.Series) bool {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/tv/"+seriesID+"/season/"+seasonNumber, ""))
	if err != nil || status != 200 || body == nil {
		return false
	}

	var episodes []models.Episode
	for _, elem := range tmdb.Arr(body, "episodes") {
		ep := tmdb.AsObj(elem)

		episodeTitle := tmdb.Str(ep, "name")
		airDate := tmdb.Str(ep, "air_date")
		runtime := tmdb.Str(ep, "runtime")
		thumbnailIMG := tmdb.Str(ep, "still_path")
		description := tmdb.Str(ep, "overview")
		seasonNum := tmdb.Str(ep, "season_number")
		episodeNumber := tmdb.Str(ep, "episode_number")
		tmdbRating := tmdb.Str(ep, "vote_average")

		if strings.TrimSpace(airDate) == "" {
			continue
		}
		parsed, err := time.Parse("2006-01-02", airDate)
		if err == nil && parsed.After(time.Now()) {
			continue
		}

		videoURL := "https://vidsrc.icu/embed/tv/" + seriesID + "/" + seasonNum + "/" + episodeNumber

		episodes = append(episodes, models.Episode{
			PosterImgURL:  strOrNil(thumbnailIMG),
			EpisodeTitle:  strOrNil(episodeTitle),
			Season:        strOrNil(seasonNum),
			EpisodeNumber: strOrNil(episodeNumber),
			AirDate:       strOrNil(airDate),
			Description:   strOrNil(description),
			Runtime:       strOrNil(runtime),
			TmdbRating:    strOrNil(tmdbRating),
			VideoURL:      videoURL,
		})
	}

	series.AllEpisodes = append(series.AllEpisodes, episodes...)
	return true
}

// extractActors mirrors UtilMethods.extractActors + extractDeepActorInfoAsync.
// ok=false means the credits call itself failed; an empty cast with ok=true
// means TMDB lists nobody.
func (g *GenerateService) extractActors(castURL string) (cast []models.Actor, ok bool) {
	body, status, err := g.tmdb.Get(castURL)
	if err != nil || status != 200 || body == nil {
		return nil, false
	}

	castArr := tmdb.Arr(body, "cast")
	results := make([]*models.Actor, len(castArr))

	var wg sync.WaitGroup
	for i, elem := range castArr {
		obj := tmdb.AsObj(elem)
		actorID := tmdb.Str(obj, "id")
		if actorID == "" {
			continue
		}
		wg.Add(1)
		go func(i int, actorID string) {
			defer wg.Done()
			results[i] = g.extractDeepActorInfo(actorID)
		}(i, actorID)
	}
	wg.Wait()

	var out []models.Actor
	for _, a := range results {
		if a != nil {
			out = append(out, *a)
		}
	}
	return out, true
}

// extractDeepActorInfo mirrors UtilMethods.extractDeepActorInfoAsync.
// Unlike lumo-movies-svc's version, series-svc never skips an actor for
// having no imdb_id — it resolves duplicates by name+image instead (see
// addAllCast), so an empty imdb_id is fine here.
func (g *GenerateService) extractDeepActorInfo(actorID string) *models.Actor {
	searchURL := g.tmdb.URL("/3/person/"+actorID, "&append_to_response=external_ids")
	body, status, err := g.tmdb.Get(searchURL)
	if err != nil || status != 200 || body == nil {
		return nil
	}

	name := tmdb.Str(body, "name")
	actorImage := tmdb.Str(body, "profile_path")
	biography := tmdb.Str(body, "biography")
	birthday := tmdb.Str(body, "birthday")
	knownFor := tmdb.Str(body, "known_for_department")
	popularity := tmdb.Str(body, "popularity")
	placeOfBirth := tmdb.Str(body, "place_of_birth")
	gender := tmdb.Str(body, "gender")

	externalIDs := tmdb.Obj(body, "external_ids")
	facebook := tmdb.Str(externalIDs, "facebook_id")
	instagram := tmdb.Str(externalIDs, "instagram_id")
	twitter := tmdb.Str(externalIDs, "twitter_id")
	youtube := tmdb.Str(externalIDs, "youtube_id")
	imdbID := tmdb.Str(externalIDs, "imdb_id")

	return &models.Actor{
		NameInRealLife:    name,
		ImageURL:          strOrNil(actorImage),
		Biography:         strOrNil(biography),
		FacebookUsername:  strOrNil(facebook),
		InstagramUsername: strOrNil(instagram),
		TwitterUsername:   strOrNil(twitter),
		YoutubeChannel:    strOrNil(youtube),
		ImdbID:            strOrNil(imdbID),
		Birthday:          strOrNil(birthday),
		KnownFor:          strOrNil(knownFor),
		Popularity:        strOrNil(popularity),
		PlaceOfBirth:      strOrNil(placeOfBirth),
		Gender:            strOrNil(gender),
	}
}

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// addAllCast mirrors SeriesService.addAllCast, resolving each TMDB actor
// against an existing DB row — by imdb_id when TMDB has one, falling back to
// (name, image) only when it doesn't. The Java original matched on
// (name, image) alone, which re-inserted an actor every time TMDB had
// swapped their profile picture since they were first saved. A matched row
// keeps its id but takes the fresh TMDB fields (new picture, popularity...),
// which saveSeries then writes back. Capped at 26 cast
// members — the Java `count++ == 25` check runs *after* the 26th actor is
// already added (post-increment compares the pre-increment value), so this
// reproduces that exact off-by-one rather than a clean 25.
func (g *GenerateService) addAllCast(ctx context.Context, allCast []models.Actor, series *models.Series) {
	for _, actor := range allCast {
		if len(series.CastList) >= 26 {
			break
		}
		// No profile picture → not in the catalog (see models.Actor.HasImage).
		if !actor.HasImage() {
			continue
		}
		resolved := actor

		var existing *models.Actor
		var err error
		if actor.ImdbID != nil {
			existing, err = g.actorsRepo.FindByIMDBID(ctx, *actor.ImdbID)
		} else {
			existing, err = g.actorsRepo.FindByNameAndImage(ctx, actor.NameInRealLife, actor.ImageURL)
		}
		if err != nil {
			log.Printf("addAllCast: looking up actor %q: %v", actor.NameInRealLife, err)
		} else if existing != nil {
			resolved.ID = existing.ID
		}

		series.CastList = append(series.CastList, resolved)
	}
}

// saveSeries mirrors SeriesService.saveSeries: skip entirely if a series
// with this exact (title, poster) already exists — the Java dedup check,
// preserved as-is even though tmdb_id (also unique) would arguably be a
// more robust key; otherwise persist any not-yet-managed cast members
// first (so they get a real id) and refresh already-known ones with the
// TMDB data addAllCast copied onto them, then the series itself with its
// images, episodes, and the resolved cast id links.
func (g *GenerateService) saveSeries(ctx context.Context, title, posterImgURL string, series *models.Series) {
	existing, err := g.repo.FindByTitleAndPoster(ctx, title, posterImgURL)
	if err != nil {
		log.Printf("saveSeries: findByTitleAndPoster(%q): %v", title, err)
		return
	}
	if existing != nil {
		return
	}

	resolvedIDs := make([]uuid.UUID, 0, len(series.CastList))
	for i := range series.CastList {
		actor := &series.CastList[i]
		isNew := actor.ID == uuid.Nil
		if err := g.actorsRepo.Save(ctx, actor); err != nil {
			log.Printf("saveSeries: persisting actor %q: %v", actor.NameInRealLife, err)
			if isNew {
				continue
			}
		}
		resolvedIDs = append(resolvedIDs, actor.ID)
	}

	if err := g.repo.InsertSeries(ctx, series, resolvedIDs); err != nil {
		log.Printf("saveSeries: insert series %q: %v", series.Title, err)
	}
}

// CheckForNewEpisodes mirrors SeriesService.checkForNewEpisodes: deletes the
// series outright, waits a second, then re-searches for it from scratch —
// wrapped in the same up-to-3-attempts/2s-backoff retry as the Java
// @Retryable(backoff = @Backoff(delay = 2000)) annotation (Spring Retry's
// own default maxAttempts is 3 when unspecified). searchForSeries itself
// runs fire-and-forget (a goroutine), same as the Java @Async method whose
// CompletableFuture the caller never awaits either.
func (g *GenerateService) CheckForNewEpisodes(ctx context.Context, req models.CheckForNewEpRequest) error {
	id, err := uuid.Parse(req.ID)
	if err != nil {
		return err
	}

	const maxAttempts = 3
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		lastErr = g.repo.DeleteByID(ctx, id)
		if lastErr == nil {
			break
		}
		if attempt < maxAttempts {
			time.Sleep(2 * time.Second)
		}
	}
	if lastErr != nil {
		return lastErr
	}

	time.Sleep(1 * time.Second)

	// Must not run the goroutine on the caller's request context: net/http
	// cancels it the instant the handler returns (right after this function
	// does), so every DB write in saveSeries — FindByTitleAndPoster,
	// actorsRepo.Save, InsertSeries — failed with "context canceled" once the
	// multi-second TMDB fetch chain finished. The delete above had already
	// gone through synchronously, so the observable effect was "the series
	// vanishes and never comes back". Same bug/fix as searchSeries in
	// handlers.go.
	bgCtx := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("checkForNewEpisodes: searchForSeries(%q) panic: %v", req.Title, rec)
				errtrack.ReportPanic("checkForNewEpisodes", rec)
			}
		}()
		g.SearchForSeries(bgCtx, req.Title)
	}()

	return nil
}
