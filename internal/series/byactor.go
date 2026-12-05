package series

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"lumo-series-svc/internal/errtrack"
	"lumo-series-svc/internal/tmdb"
)

// POST /add-series-by-actor/{imdb_id} — the series half of the actor page's
// "Check for more titles with …" button (the movies half is
// lumo-movies-generator-by-actors' /add-movies-by-actor; the gateway calls
// both). Fire-and-forget: the caller gets a 200 at once, the actor's TV
// credits are pulled into the catalog in the background.

// personIDRe: an IMDb person id, e.g. nm1500155.
var personIDRe = regexp.MustCompile(`^nm[0-9]{5,10}$`)

// maxActorSeries caps one request: a busy actor has 100+ TV credits, and
// each new series costs a dozen TMDB calls (every season).
const maxActorSeries = 40

// skippedTVGenres: talk shows, news and reality — an actor is there as a
// guest ("Self"), not in a role.
var skippedTVGenres = map[string]bool{"10767": true, "10763": true, "10764": true}

// pickActorSeries picks the TMDB tv ids worth adding from a
// /person/{id}/tv_credits "cast" list: real roles only (no "Self" guest
// spots, no talk/news/reality shows), each id once, most popular first in
// TMDB's order, at most maxActorSeries.
func pickActorSeries(cast []any) []string {
	seen := map[string]bool{}
	var ids []string
	for _, elem := range cast {
		credit := tmdb.AsObj(elem)
		if credit == nil {
			continue
		}
		id := tmdb.Str(credit, "id")
		if id == "" || seen[id] {
			continue
		}
		if isSelfCredit(tmdb.Str(credit, "character")) {
			continue
		}
		skip := false
		for _, genre := range tmdb.Arr(credit, "genre_ids") {
			if skippedTVGenres[tmdbNumber(genre)] {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		if len(ids) == maxActorSeries {
			break
		}
	}
	return ids
}

func isSelfCredit(character string) bool {
	c := strings.ToLower(strings.TrimSpace(character))
	for _, self := range []string{"self", "himself", "herself", "themselves", "themself"} {
		if c == self || strings.HasPrefix(c, self+" ") || strings.HasPrefix(c, self+"-") || strings.HasPrefix(c, self+" (") {
			return true
		}
	}
	return false
}

// tmdbNumber turns a JSON number (float64 after decoding) into "10767".
func tmdbNumber(v any) string {
	return tmdb.Str(map[string]any{"v": v}, "v")
}

func (h *Handlers) addSeriesByActor(w http.ResponseWriter, r *http.Request) {
	imdbID := strings.TrimSpace(r.PathValue("imdb_id"))
	if !personIDRe.MatchString(imdbID) {
		http.Error(w, "an IMDb person id (nm…) is required", http.StatusBadRequest)
		return
	}
	// Not r.Context(): it is cancelled as soon as this handler returns.
	ctx := context.WithoutCancel(r.Context())
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("addSeriesByActor(%q) panic: %v", imdbID, rec)
				errtrack.ReportPanic("addSeriesByActor", rec)
			}
		}()
		h.gen.AddSeriesByActor(ctx, imdbID)
	}()
	w.WriteHeader(http.StatusOK)
}

// AddSeriesByActor resolves the TMDB person behind an IMDb id, then adds
// each of their series (pickActorSeries) that the catalog doesn't have
// yet, two at a time. Returns once all of them are done.
func (g *GenerateService) AddSeriesByActor(ctx context.Context, imdbID string) {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/find/"+url.PathEscape(imdbID), "&external_source=imdb_id"))
	if err != nil || status != http.StatusOK || body == nil {
		log.Printf("addSeriesByActor(%q): /find failed (status=%d): %v", imdbID, status, err)
		return
	}
	people := tmdb.Arr(body, "person_results")
	if len(people) == 0 {
		log.Printf("addSeriesByActor(%q): no TMDB person", imdbID)
		return
	}
	personID := tmdb.Str(tmdb.AsObj(people[0]), "id")
	if personID == "" {
		return
	}

	credits, status, err := g.tmdb.Get(g.tmdb.URL("/3/person/"+personID+"/tv_credits", ""))
	if err != nil || status != http.StatusOK || credits == nil {
		log.Printf("addSeriesByActor(%q): tv_credits failed (status=%d): %v", imdbID, status, err)
		return
	}
	ids := pickActorSeries(tmdb.Arr(credits, "cast"))
	log.Printf("addSeriesByActor(%q): %d series to check", imdbID, len(ids))

	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for _, id := range ids {
		if g.seriesExists(ctx, id) {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("addSeriesByActor: series %s panic: %v", id, rec)
					errtrack.ReportPanic("addSeriesByActor", rec)
				}
			}()
			g.addSeriesByID(ctx, id)
		}(id)
	}
	wg.Wait()
}

// seriesExists: already in the catalog (by TMDB id) — nothing to fetch.
// Unknown on a DB error, so the series is tried (saveSeries checks again).
func (g *GenerateService) seriesExists(ctx context.Context, tmdbID string) bool {
	if g.existsByTmdbID != nil {
		return g.existsByTmdbID(ctx, tmdbID)
	}
	if g.repo == nil {
		return false
	}
	existing, err := g.repo.FindByTmdbID(ctx, tmdbID)
	return err == nil && existing != nil
}

func (g *GenerateService) addSeriesByID(ctx context.Context, tmdbID string) {
	if g.addByID != nil {
		g.addByID(ctx, tmdbID)
		return
	}
	g.SearchForSeriesByID(ctx, tmdbID)
}
