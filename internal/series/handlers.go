package series

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"lumo-series-svc/internal/authmw"
	"lumo-series-svc/internal/errtrack"
	"lumo-series-svc/internal/i18n"
	"lumo-series-svc/internal/models"
	"lumo-series-svc/internal/semantic"
)

// Handlers mirrors SeriesController + SeriesCommentsController +
// ActorController — same paths, same params, same status codes.
type Handlers struct {
	svc *Service
	gen *GenerateService
	tr  *i18n.Translator
}

// WithTranslator turns on ?lang=bg|el|es for the catalog's read endpoints.
func (h *Handlers) WithTranslator(tr *i18n.Translator) *Handlers {
	h.tr = tr
	return h
}

func NewHandlers(svc *Service, gen *GenerateService) *Handlers {
	return &Handlers{svc: svc, gen: gen}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON: %v", err)
	}
}

func queryInt(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func optStr(r *http.Request, key string) *string {
	v := r.URL.Query().Get(key)
	if v == "" {
		return nil
	}
	return &v
}

// Register wires every route onto mux — mirrors the @GetMapping/@PostMapping/
// etc. annotations exactly, path for path.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /getSeriesByTmdbId/{tmdbId}", h.getSeriesByTmdbID)
	mux.HandleFunc("POST /check-for-new-episodes", h.checkForNewEpisodes)
	mux.HandleFunc("GET /search-series-matching-results/{searchTitle}", h.searchSeriesMatchingResults)
	mux.HandleFunc("GET /get-searched-series-count", h.getSearchedSeriesCount)
	mux.HandleFunc("GET /get-series-by-title", h.getSeriesByTitle)
	mux.HandleFunc("GET /get-series-count-by-genre", h.getSeriesCountByGenre)
	mux.HandleFunc("GET /get-next-twenty-series-by-genre", h.getNextTwentySeriesByGenre)
	mux.HandleFunc("GET /get-next-thirty-series", h.getNextThirtySeries)
	mux.HandleFunc("GET /get-series-details", h.getSeriesDetails)
	mux.HandleFunc("GET /get-series-titles", h.getSeriesTitles)
	mux.HandleFunc("GET /get-series-facts", h.getSeriesFacts)
	mux.HandleFunc("GET /get-all-series-count", h.getAllSeriesCount)
	mux.HandleFunc("POST /search-series", h.searchSeries)
	mux.HandleFunc("GET /discover-series", h.discoverSeries)
	mux.HandleFunc("GET /discover-series-count", h.discoverSeriesCount)
	mux.HandleFunc("GET /get-series-years", h.getSeriesYears)
	mux.HandleFunc("GET /suggest-series-actors", h.suggestSeriesActors)
	mux.HandleFunc("GET /get-actor", h.getActor)
	mux.HandleFunc("GET /actor/latest-series/{imdb_id}", h.actorLatestSeries)

	mux.HandleFunc("GET /get50episodesWithoutSubtitles", h.getEpisodesWithoutSubtitles)
	mux.HandleFunc("GET /get-episodes-for-subtitle-backfill", h.getEpisodesForSubtitleBackfill)
	mux.HandleFunc("GET /get-newest-episodes-for-subtitle-fallback", h.getNewestEpisodesForSubtitleFallback)
	mux.HandleFunc("GET /get-recent-episodes-for-subtitle-recheck", h.getRecentEpisodesForSubtitleRecheck)
	mux.HandleFunc("POST /mark-subtitle-checked", h.markSubtitleChecked)
	mux.HandleFunc("POST /add-subtitles", h.addSubtitles)
	mux.HandleFunc("POST /set-bg-audio-series", h.setBgAudioSeries)
	mux.HandleFunc("POST /ensure-series", h.ensureSeries)
	mux.HandleFunc("POST /add-series-by-actor/{imdb_id}", h.addSeriesByActor)

	mux.HandleFunc("POST /post-series-comment", h.postComment)
	mux.HandleFunc("PUT /update-series-comment", h.updateSeriesComment)
	mux.HandleFunc("DELETE /delete-series-comment", h.deleteSeriesComment)
	mux.HandleFunc("GET /get-next-10-series-comments", h.getNext10Comments)
	mux.HandleFunc("PUT /react-series-comment", h.reactToComment)
	mux.HandleFunc("GET /get-series-comments-reactions", h.getSeriesCommentsReactions)
}

// --- Series endpoints ---

// getSeriesByTmdbID and getSeriesDetails both route to the same underlying
// lookup, same as SeriesController.getSeriesByTmdbId/getConcreteSeriesDetails
// both calling seriesService.getSeriesByTmdbId. A miss writes a bare `null`
// JSON body with HTTP 200 — not a 404 — matching the Java native query's
// null-returning behavior exactly.
func (h *Handlers) getSeriesByTmdbID(w http.ResponseWriter, r *http.Request) {
	tmdbID := r.PathValue("tmdbId")
	h.respondSeriesByTmdbID(w, r, tmdbID)
}

func (h *Handlers) getSeriesDetails(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	h.respondSeriesByTmdbID(w, r, id)
}

func (h *Handlers) respondSeriesByTmdbID(w http.ResponseWriter, r *http.Request, tmdbID string) {
	series, err := h.svc.GetSeriesByTmdbID(r.Context(), tmdbID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, series) // series may be nil -> encodes as JSON null
}

func (h *Handlers) checkForNewEpisodes(w http.ResponseWriter, r *http.Request) {
	var req models.CheckForNewEpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Matches SeriesController.checkForNewEpisodes's try/catch: errors are
	// logged, never surfaced to the caller as a non-200 response.
	if err := h.gen.CheckForNewEpisodes(r.Context(), req); err != nil {
		log.Printf("checkForNewEpisodes(%q): %v", req.ID, err)
	}
}

func (h *Handlers) searchSeriesMatchingResults(w http.ResponseWriter, r *http.Request) {
	searchTitle := r.PathValue("searchTitle")
	limit := queryInt(r, "limit", 10)
	offset := queryInt(r, "offset", 0)
	results, err := h.svc.SearchSeriesMatchingResults(r.Context(), searchTitle, limit, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, results)
}

func (h *Handlers) getSearchedSeriesCount(w http.ResponseWriter, r *http.Request) {
	count, err := h.svc.GetSearchedSeriesCount(r.Context(), r.URL.Query().Get("title"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, count)
}

func (h *Handlers) getSeriesByTitle(w http.ResponseWriter, r *http.Request) {
	results, err := h.svc.GetSeriesByTitle(r.Context(), r.URL.Query().Get("title"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, results)
}

func (h *Handlers) getSeriesCountByGenre(w http.ResponseWriter, r *http.Request) {
	count, err := h.svc.FindSeriesCountByGenre(r.Context(), r.URL.Query().Get("genres"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, count)
}

func (h *Handlers) getNextTwentySeriesByGenre(w http.ResponseWriter, r *http.Request) {
	page := queryInt(r, "page", 0)
	size := queryInt(r, "size", 20)
	genre := r.URL.Query().Get("receivedGenre")

	results, err := h.svc.GetNextTwentySeriesByGenre(r.Context(), genre, page, size)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, results)
}

func (h *Handlers) getNextThirtySeries(w http.ResponseWriter, r *http.Request) {
	page := queryInt(r, "page", 0)
	size := queryInt(r, "size", 30)

	results, err := h.svc.GetEveryThirtySeries(r.Context(), page, size)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, results)
}

func (h *Handlers) getAllSeriesCount(w http.ResponseWriter, r *http.Request) {
	count, err := h.svc.GetAllSeriesCount(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, count)
}

// searchSeries mirrors SeriesController.searchSeries — note this one binds
// `title` as a query/form param (@RequestParam), unlike lumo-movies-svc's
// /search-movies which reads a raw request body.
func (h *Handlers) searchSeries(w http.ResponseWriter, r *http.Request) {
	title := r.URL.Query().Get("title")
	if title == "" {
		_ = r.ParseForm()
		title = r.PostFormValue("title")
	}

	// Must not use r.Context() inside the goroutine: net/http cancels the
	// request context as soon as this handler returns, which happens almost
	// immediately here — every downstream DB write in SearchForSeries would
	// then fail with "context canceled" after the (real, multi-second) TMDB
	// fetches finish. WithoutCancel keeps any request-scoped values without
	// inheriting that cancellation (same bug/fix as lumo-movies-generator-by-actors's
	// addMoviesByActor).
	ctx := context.WithoutCancel(r.Context())
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("searchSeries(%q) panic: %v", title, rec)
				errtrack.ReportPanic("searchSeries", rec)
			}
		}()
		h.gen.SearchForSeries(ctx, title)
	}()
}

func (h *Handlers) discoverSeries(w http.ResponseWriter, r *http.Request) {
	genre := optStr(r, "genre")
	// Search by description (internal/semantic): ?about=…
	about := semantic.CleanQuery(r.URL.Query().Get("about"))
	year := optStr(r, "year")
	actorName := optStr(r, "actorName")
	network := optStr(r, "network")
	sort := optStr(r, "sort")
	page := queryInt(r, "page", 0)
	size := queryInt(r, "size", 30)

	results, err := h.svc.GetDiscoverSeries(r.Context(), genre, year, actorName, network, sort, bgAudioFilter(r), page, size, about)
	if errors.Is(err, semantic.ErrUnavailable) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, results)
}

func (h *Handlers) getSeriesYears(w http.ResponseWriter, r *http.Request) {
	years, err := h.svc.GetSeriesYears(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if years == nil {
		years = []string{}
	}
	writeJSON(w, years)
}

func (h *Handlers) discoverSeriesCount(w http.ResponseWriter, r *http.Request) {
	genre := optStr(r, "genre")
	// Search by description (internal/semantic): ?about=…
	about := semantic.CleanQuery(r.URL.Query().Get("about"))
	year := optStr(r, "year")
	actorName := optStr(r, "actorName")
	network := optStr(r, "network")

	count, err := h.svc.GetDiscoverSeriesCount(r.Context(), genre, year, actorName, network, bgAudioFilter(r), about)
	if errors.Is(err, semantic.ErrUnavailable) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, count)
}

func (h *Handlers) suggestSeriesActors(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("query")
	results, err := h.gen.actorsRepo.SuggestActors(r.Context(), query, 8)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, results)
}

func (h *Handlers) actorLatestSeries(w http.ResponseWriter, r *http.Request) {
	imdbID := r.PathValue("imdb_id")
	results, err := h.svc.GetActorLatestSeries(r.Context(), imdbID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, results)
}

func (h *Handlers) getEpisodesWithoutSubtitles(w http.ResponseWriter, r *http.Request) {
	results, err := h.svc.GetEpisodesWithoutSubtitles(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, results)
}

// getRecentEpisodesForSubtitleRecheck lets lumo-series-subtitles-svc's
// periodic recheck revisit fresh episodes it already checked once. ?months
// defaults to 6 and is clamped to 1..24.
func (h *Handlers) getRecentEpisodesForSubtitleRecheck(w http.ResponseWriter, r *http.Request) {
	months := min(max(queryInt(r, "months", 6), 1), 24)
	results, err := h.svc.GetRecentEpisodesForSubtitleRecheck(r.Context(), months, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, results)
}

// getEpisodesForSubtitleBackfill pages through the whole catalog for
// lumo-series-subtitles-svc's backfill: ?after=<last tmdbId of the previous
// page> (empty for the first), ?series = series per page, default 5,
// clamped to 1..50, ?provider=<name> leaves out the episodes that provider
// already checked, ?checkedBy=<a>,<b> keeps only episodes all of those
// already checked. An empty array means the end.
func (h *Handlers) getEpisodesForSubtitleBackfill(w http.ResponseWriter, r *http.Request) {
	seriesLimit := min(max(queryInt(r, "series", 5), 1), 50)
	provider := r.URL.Query().Get("provider")
	if provider != "" && !SubtitleProviders[provider] {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	checkedBy, ok := checkedByParam(r)
	if !ok {
		http.Error(w, "unknown provider in checkedBy", http.StatusBadRequest)
		return
	}
	results, err := h.svc.GetEpisodesForSubtitleBackfill(r.Context(), r.URL.Query().Get("after"), seriesLimit, provider, checkedBy)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, results)
}

// checkedByParam reads ?checkedBy=<provider>,<provider>: only titles every
// one of those providers has already checked are returned. Unknown names
// are rejected; empty means no filter.
func checkedByParam(r *http.Request) ([]string, bool) {
	out := []string{}
	for _, p := range strings.Split(r.URL.Query().Get("checkedBy"), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !SubtitleProviders[p] {
			return nil, false
		}
		out = append(out, p)
	}
	return out, true
}

// getNewestEpisodesForSubtitleFallback feeds cloud-series-subtitles-generators,
// newest aired episodes first: ?provider=<name> (its own name),
// ?checkedBy=<a>,<b> (only episodes all of those already checked),
// ?recheckSince=YYYY-MM-DD (episodes aired since then come back even if
// provider checked them), ?beforeDate=&beforeId=&beforeSeason=&beforeEpisode=
// (the last row of the previous page), ?limit defaults to 100, clamped to
// 1..500. An empty array means the end.
func (h *Handlers) getNewestEpisodesForSubtitleFallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := min(max(queryInt(r, "limit", 100), 1), 500)
	provider := q.Get("provider")
	if provider != "" && !SubtitleProviders[provider] {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	checkedBy, ok := checkedByParam(r)
	if !ok {
		http.Error(w, "unknown provider in checkedBy", http.StatusBadRequest)
		return
	}
	results, err := h.svc.GetNewestEpisodesForSubtitleFallback(r.Context(), provider, checkedBy,
		q.Get("recheckSince"), q.Get("beforeDate"), q.Get("beforeId"),
		queryInt(r, "beforeSeason", 0), queryInt(r, "beforeEpisode", 0), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, results)
}

type markSubtitleCheckedRequest struct {
	TmdbID   string `json:"tmdbId"`
	Provider string `json:"provider"`
	Episodes []struct {
		Season        int32 `json:"season"`
		EpisodeNumber int32 `json:"episodeNumber"`
	} `json:"episodes"`
}

// markSubtitleChecked records that a subtitle provider looked some episodes
// of one series up — lumo-series-subtitles-svc calls it after every lookup
// that got a real answer (found, not on the site, no Bulgarian subtitle),
// never after an error, so failed lookups get retried. Answers
// {"marked": <episode rows matched>}.
func (h *Handlers) markSubtitleChecked(w http.ResponseWriter, r *http.Request) {
	var req markSubtitleCheckedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.TmdbID == "" || !SubtitleProviders[req.Provider] || len(req.Episodes) == 0 {
		http.Error(w, "tmdbId, a known provider and episodes are required", http.StatusBadRequest)
		return
	}

	seasons := make([]int32, len(req.Episodes))
	episodes := make([]int32, len(req.Episodes))
	for i, e := range req.Episodes {
		seasons[i], episodes[i] = e.Season, e.EpisodeNumber
	}

	marked, err := h.svc.MarkEpisodesSubtitleChecked(r.Context(), req.TmdbID, req.Provider, seasons, episodes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int64{"marked": marked})
}

type addSubtitlesRequest struct {
	TmdbID         string `json:"tmdbId"`
	Season         string `json:"season"`
	EpisodeNumber  string `json:"episodeNumber"`
	PlayersChecked bool   `json:"playersChecked"`
}

func (h *Handlers) addSubtitles(w http.ResponseWriter, r *http.Request) {
	var req addSubtitlesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.TmdbID == "" || req.Season == "" || req.EpisodeNumber == "" {
		http.Error(w, "tmdbId, season and episodeNumber are required", http.StatusBadRequest)
		return
	}

	if err := h.svc.AddSubtitles(r.Context(), req.TmdbID, req.Season, req.EpisodeNumber, req.PlayersChecked); err != nil {
		if err == ErrEpisodeNotFound {
			http.Error(w, "Episode not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// --- Comments endpoints (protected: post/update/delete/react) ---

func (h *Handlers) postComment(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	authorID := authmw.ClerkUserID(r)

	err := h.svc.PostComment(r.Context(),
		q.Get("authorUsername"), q.Get("authorFullName"), q.Get("authorImgURL"),
		q.Get("commentText"), q.Get("createdAt"), authorID, q.Get("movieId"))
	if err != nil {
		writeServiceError(w, err)
	}
}

func (h *Handlers) updateSeriesComment(w http.ResponseWriter, r *http.Request) {
	commentID := r.URL.Query().Get("commentId")
	seriesID := r.URL.Query().Get("movieId")
	commentText := r.URL.Query().Get("commentText")
	requesterID := authmw.ClerkUserID(r)

	if err := h.svc.UpdateSeriesComment(r.Context(), commentID, seriesID, commentText, requesterID); err != nil {
		writeServiceError(w, err)
	}
}

func (h *Handlers) deleteSeriesComment(w http.ResponseWriter, r *http.Request) {
	commentID := r.URL.Query().Get("commentId")
	seriesID := r.URL.Query().Get("movieId")
	requesterID := authmw.ClerkUserID(r)

	if err := h.svc.DeleteSeriesComment(r.Context(), commentID, seriesID, requesterID); err != nil {
		writeServiceError(w, err)
	}
}

func (h *Handlers) getNext10Comments(w http.ResponseWriter, r *http.Request) {
	order := queryInt(r, "order", 1)
	seriesIDStr := r.URL.Query().Get("currentCinemaRecordId")

	seriesID, err := uuid.Parse(seriesIDStr)
	if err != nil {
		http.Error(w, "invalid currentCinemaRecordId", http.StatusBadRequest) // a bad id is the caller's mistake, not a server error
		return
	}

	comments, err := h.svc.GetNext10Comments(r.Context(), order, seriesID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, comments)
}

func (h *Handlers) reactToComment(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	requesterID := authmw.ClerkUserID(r)

	err := h.svc.ReactToComment(r.Context(),
		q.Get("commentId"), q.Get("reactionType"), requesterID,
		q.Get("authorUsername"), q.Get("authorFullName"), q.Get("authorImgURL"))
	if err != nil {
		writeServiceError(w, err)
	}
}

func (h *Handlers) getSeriesCommentsReactions(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("commentIds")
	var ids []uuid.UUID
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := uuid.Parse(part)
		if err != nil {
			http.Error(w, "invalid commentIds", http.StatusBadRequest) // a bad id is the caller's mistake, not a server error
			return
		}
		ids = append(ids, id)
	}

	result, err := h.svc.GetReactionsForComments(r.Context(), ids)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, result)
}

// writeServiceError mirrors the two @ResponseStatus exceptions
// (CommentNotFoundException -> 404, CommentNotOwnedException -> 403) —
// anything else (including SeriesNotFoundException, which carries no
// @ResponseStatus in the Java source) falls through to Spring's default: 500.
func writeServiceError(w http.ResponseWriter, err error) {
	switch err {
	case ErrCommentNotFound:
		http.Error(w, err.Error(), http.StatusNotFound)
	case ErrCommentNotOwned:
		http.Error(w, err.Error(), http.StatusForbidden)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// getActor serves one actor by IMDb id — translated on ?lang — so the actor
// page can show the visitor's current language (and open without a castList).
func (h *Handlers) getActor(w http.ResponseWriter, r *http.Request) {
	actor, err := h.gen.actorsRepo.FindByIMDBID(r.Context(), r.URL.Query().Get("imdbId"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if actor == nil {
		http.NotFound(w, r)
		return
	}
	h.tr.WriteJSON(w, r, actor)
}
