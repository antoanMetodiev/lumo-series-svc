package series

// New episodes without the "Check for new episodes" button (2026-12-06).
//
// Every few hours the service asks TMDB, for each series in the catalog, which
// episode aired last (/3/tv/{id} → last_episode_to_air). When that episode is
// not in our episodes table, it reads the seasons that are short and inserts
// only the aired episodes we lack. Nothing is deleted: the series keeps its
// id, comments, subtitles and players (the button deletes and re-adds the
// whole series, which is why it is not reused here). The button stays.
//
// TMDB has list endpoints too (/tv/changes, /tv/on_the_air, /tv/airing_today),
// but they cover all of TMDB; asking about our ~1k series directly is a few
// minutes of requests and never misses one. Series that ended and are
// complete are skipped for a week.
//
// The insert fires the cache-purge triggers (internal/cachepurge), and
// enrich.Title adds the Bulgarian names of the new episodes.
//
// Oracle only (the Render copies use the read-only Aiven replicas).

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/enrich"
	"lumo-series-svc/internal/errtrack"
	"lumo-series-svc/internal/models"
	"lumo-series-svc/internal/tmdb"
)

const (
	// NewEpisodesInterval: how often the whole catalog is checked.
	NewEpisodesInterval = 3 * time.Hour
	// newEpisodesFirstRun: the first pass, a little after start.
	newEpisodesFirstRun = 5 * time.Minute
	// newEpisodesPace: pause between two series (TMDB allows ~50 req/s; this
	// keeps one pass of ~1k series to a few minutes and light).
	newEpisodesPace = 250 * time.Millisecond
	// endedSkip: an ended series we already have in full is asked about again
	// after this long (TMDB sometimes revives or corrects one).
	endedSkip = 7 * 24 * time.Hour
)

// EpisodeKey is one episode: season and number.
type EpisodeKey struct{ Season, Episode int }

// CatalogSeries is what the check needs of one of our series.
type CatalogSeries struct {
	ID     uuid.UUID
	TmdbID string
	Title  string
}

// SeasonInfo is one season in TMDB's /3/tv/{id} answer.
type SeasonInfo struct {
	Number       int
	EpisodeCount int
	AirDate      string
}

// TVStatus is the part of /3/tv/{id} the check reads.
type TVStatus struct {
	Status    string      // "Returning Series", "Ended", "Canceled", …
	LastAired *EpisodeKey // nil: nothing aired yet
	Seasons   []SeasonInfo
}

// episodeStore is the database side (Repository in production).
type episodeStore interface {
	SeriesForEpisodeCheck(ctx context.Context) ([]CatalogSeries, error)
	EpisodeKeys(ctx context.Context, seriesID uuid.UUID) (map[EpisodeKey]bool, error)
	AddMissingEpisodes(ctx context.Context, seriesID uuid.UUID, eps []models.Episode) (int, error)
}

// episodeSource is the TMDB side (GenerateService in production).
type episodeSource interface {
	TVStatus(tmdbID string) (*TVStatus, error)
	SeasonEpisodes(tmdbID string, season int) ([]models.Episode, error)
}

var errSeasonUnavailable = errors.New("TMDB season not available")

// NewEpisodes is the background check.
type NewEpisodes struct {
	store    episodeStore
	source   episodeSource
	enrich   func(tmdbID string) // enrich.Title for the new episodes' translations
	now      func() time.Time
	pace     time.Duration
	skipTill map[string]time.Time // tmdb id → ended and complete, skip until
}

func NewNewEpisodes(repo *Repository, gen *GenerateService, pool *pgxpool.Pool) *NewEpisodes {
	return &NewEpisodes{
		store:    repo,
		source:   gen,
		enrich:   func(tmdbID string) { enrich.Title(pool, "tv", tmdbID) },
		now:      time.Now,
		pace:     newEpisodesPace,
		skipTill: map[string]time.Time{},
	}
}

// NewEpisodesDisabled: off on Render and on request.
func NewEpisodesDisabled() bool {
	return os.Getenv("RENDER") == "true" || os.Getenv("NEW_EPISODES_DISABLED") == "true"
}

// Start runs a pass a few minutes after start, then every NewEpisodesInterval.
func (n *NewEpisodes) Start(ctx context.Context) {
	if NewEpisodesDisabled() {
		log.Printf("new episodes: disabled on this instance")
		return
	}
	go func() {
		ctx := context.WithoutCancel(ctx)
		time.Sleep(newEpisodesFirstRun)
		for {
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						log.Printf("new episodes: panic: %v", rec)
						errtrack.ReportPanic("newEpisodes", rec)
					}
				}()
				checked, added, err := n.RunOnce(ctx)
				if err != nil {
					log.Printf("new episodes: %v", err)
				}
				log.Printf("new episodes: checked %d series, added %d episodes", checked, added)
			}()
			time.Sleep(NewEpisodesInterval)
		}
	}()
}

// RunOnce checks every series once: how many were asked about TMDB, and how
// many episodes were added.
func (n *NewEpisodes) RunOnce(ctx context.Context) (checked, added int, err error) {
	list, err := n.store.SeriesForEpisodeCheck(ctx)
	if err != nil {
		return 0, 0, err
	}
	for i, s := range list {
		if i > 0 && n.pace > 0 {
			time.Sleep(n.pace)
		}
		if until, ok := n.skipTill[s.TmdbID]; ok && n.now().Before(until) {
			continue
		}
		checked++
		got, err := n.checkOne(ctx, s)
		if err != nil {
			log.Printf("new episodes: %s (%s): %v", s.Title, s.TmdbID, err)
			continue
		}
		if got > 0 {
			log.Printf("new episodes: %s (%s): +%d", s.Title, s.TmdbID, got)
			added += got
			n.enrich(s.TmdbID)
		}
	}
	return checked, added, nil
}

// checkOne adds the aired episodes of one series that we lack.
func (n *NewEpisodes) checkOne(ctx context.Context, s CatalogSeries) (int, error) {
	st, err := n.source.TVStatus(s.TmdbID)
	if err != nil || st == nil || st.LastAired == nil {
		return 0, err
	}
	have, err := n.store.EpisodeKeys(ctx, s.ID)
	if err != nil {
		return 0, err
	}
	ended := st.Status == "Ended" || st.Status == "Canceled"
	if have[*st.LastAired] {
		if ended {
			n.skipTill[s.TmdbID] = n.now().Add(endedSkip)
		}
		return 0, nil
	}

	added := 0
	for _, season := range SeasonsToFetch(st, have, n.now()) {
		eps, err := n.source.SeasonEpisodes(s.TmdbID, season)
		if err != nil {
			return added, err
		}
		var missing []models.Episode
		for _, ep := range eps {
			if k, ok := keyOf(ep); ok && !have[k] {
				missing = append(missing, ep)
			}
		}
		if len(missing) == 0 {
			continue
		}
		got, err := n.store.AddMissingEpisodes(ctx, s.ID, missing)
		added += got
		if err != nil {
			return added, err
		}
	}
	return added, nil
}

// SeasonsToFetch: the regular seasons up to the last aired one that have
// already started and where we have fewer episodes than TMDB says aired.
func SeasonsToFetch(st *TVStatus, have map[EpisodeKey]bool, now time.Time) []int {
	if st == nil || st.LastAired == nil {
		return nil
	}
	count := map[int]int{}
	for k := range have {
		count[k.Season]++
	}
	var out []int
	for _, s := range st.Seasons {
		if s.Number <= 0 || s.Number > st.LastAired.Season || strings.TrimSpace(s.AirDate) == "" {
			continue
		}
		if d, err := time.Parse("2006-01-02", s.AirDate); err != nil || d.After(now) {
			continue
		}
		aired := s.EpisodeCount
		if s.Number == st.LastAired.Season {
			aired = st.LastAired.Episode
		}
		if count[s.Number] < aired {
			out = append(out, s.Number)
		}
	}
	return out
}

func keyOf(ep models.Episode) (EpisodeKey, bool) {
	if ep.Season == nil || ep.EpisodeNumber == nil {
		return EpisodeKey{}, false
	}
	s, err1 := strconv.Atoi(strings.TrimSpace(*ep.Season))
	e, err2 := strconv.Atoi(strings.TrimSpace(*ep.EpisodeNumber))
	return EpisodeKey{s, e}, err1 == nil && err2 == nil
}

// --- TMDB side (GenerateService) ---

// TVStatus reads /3/tv/{id}: status, last aired episode, seasons.
func (g *GenerateService) TVStatus(tmdbID string) (*TVStatus, error) {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/tv/"+tmdbID, ""))
	if err != nil {
		return nil, err
	}
	if status != 200 || body == nil {
		return nil, nil
	}
	return ParseTVStatus(body), nil
}

// ParseTVStatus picks the check's fields out of a /3/tv/{id} body.
func ParseTVStatus(body map[string]any) *TVStatus {
	st := &TVStatus{Status: tmdb.Str(body, "status")}
	if last := tmdb.Obj(body, "last_episode_to_air"); last != nil {
		s, err1 := strconv.Atoi(tmdb.Str(last, "season_number"))
		e, err2 := strconv.Atoi(tmdb.Str(last, "episode_number"))
		if err1 == nil && err2 == nil {
			st.LastAired = &EpisodeKey{s, e}
		}
	}
	for _, elem := range tmdb.Arr(body, "seasons") {
		obj := tmdb.AsObj(elem)
		num, err := strconv.Atoi(tmdb.Str(obj, "season_number"))
		if err != nil {
			continue
		}
		cnt, _ := strconv.Atoi(tmdb.Str(obj, "episode_count"))
		st.Seasons = append(st.Seasons, SeasonInfo{Number: num, EpisodeCount: cnt, AirDate: tmdb.Str(obj, "air_date")})
	}
	return st
}

// SeasonEpisodes: the aired episodes of one season, built exactly like a newly
// added series' episodes (extractSeasonDetails).
func (g *GenerateService) SeasonEpisodes(tmdbID string, season int) ([]models.Episode, error) {
	tmp := &models.Series{}
	if !g.extractSeasonDetails(tmdbID, strconv.Itoa(season), tmp) {
		return nil, errSeasonUnavailable
	}
	return tmp.AllEpisodes, nil
}
