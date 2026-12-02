package series

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lumo-series-svc/internal/tmdb"
)

// БГ аудио for series — same shape as lumo-movies-svc's:
//
//	POST /set-bg-audio-series {"tmdbIds": [...]} — the series that have at
//	  least one episode with a Bulgarian dub (lumo-series-subtitles-svc sends
//	  the full list); has_bg_audio drives the card badge and ?audio=bg.
//	POST /ensure-series {"tmdbId"|"imdbId"|"title"+"year"} — find the series
//	  on TMDB and add it to the catalog if it isn't there, so a dubbed series
//	  we don't have yet isn't lost.

func bgAudioFilter(r *http.Request) bool {
	return r.URL.Query().Get("audio") == "bg"
}

type setBgAudioSeriesRequest struct {
	TmdbIDs []string `json:"tmdbIds"`
}

// An empty list is refused: it would clear every flag, and a crawl that
// found nothing is a broken crawl.
func (h *Handlers) setBgAudioSeries(w http.ResponseWriter, r *http.Request) {
	var req setBgAudioSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.TmdbIDs) == 0 {
		http.Error(w, "tmdbIds must not be empty", http.StatusBadRequest)
		return
	}
	count, err := h.gen.repo.SetBgAudioSeries(r.Context(), req.TmdbIDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int64{"bgAudioSeries": count})
}

type ensureSeriesRequest struct {
	TmdbID string `json:"tmdbId"`
	ImdbID string `json:"imdbId"`
	Title  string `json:"title"`
	Year   string `json:"year"`
}

type ensureSeriesResponse struct {
	TmdbID    string `json:"tmdbId"`
	InCatalog bool   `json:"inCatalog"`
	Added     bool   `json:"added"`
}

var imdbIDRe = regexp.MustCompile(`^tt\d{5,10}$`)

// 404 when TMDB has no confident match.
func (h *Handlers) ensureSeries(w http.ResponseWriter, r *http.Request) {
	var req ensureSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	req.TmdbID = strings.TrimSpace(req.TmdbID)
	req.ImdbID = strings.TrimSpace(req.ImdbID)
	req.Title = strings.TrimSpace(req.Title)
	req.Year = strings.TrimSpace(req.Year)
	if req.TmdbID == "" && !imdbIDRe.MatchString(req.ImdbID) && req.Title == "" {
		http.Error(w, "tmdbId, imdbId or title is required", http.StatusBadRequest)
		return
	}

	// Adding a series walks every season on TMDB; don't let the caller's
	// timeout cut it in half.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Minute)
	defer cancel()

	tmdbID := req.TmdbID
	if tmdbID == "" && req.ImdbID != "" {
		tmdbID = h.gen.findTmdbIDByImdb(req.ImdbID)
	}
	if tmdbID == "" && req.Title != "" {
		tmdbID = h.gen.findTmdbIDByTitle(req.Title, req.Year)
	}
	if tmdbID == "" {
		http.Error(w, "no confident TMDB match", http.StatusNotFound)
		return
	}

	resp := ensureSeriesResponse{TmdbID: tmdbID}
	existing, err := h.gen.repo.FindByTmdbID(ctx, tmdbID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if existing == nil {
		h.gen.SearchForSeriesByID(ctx, tmdbID)
		if existing, err = h.gen.repo.FindByTmdbID(ctx, tmdbID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp.Added = existing != nil
	}
	resp.InCatalog = existing != nil
	writeJSON(w, resp)
}

func (g *GenerateService) findTmdbIDByImdb(imdbID string) string {
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/find/"+url.PathEscape(imdbID), "&external_source=imdb_id"))
	if err != nil || status != http.StatusOK {
		return ""
	}
	for _, elem := range tmdb.Arr(body, "tv_results") {
		if id := tmdb.Str(tmdb.AsObj(elem), "id"); id != "" {
			return id
		}
	}
	return ""
}

// findTmdbIDByTitle: an exact name (or original name) match whose first air
// year is the given one (±1), or any year when none is given (series pages
// often show only the season). A Bulgarian name is searched in bg-BG.
func (g *GenerateService) findTmdbIDByTitle(title, year string) string {
	extra := "&query=" + url.QueryEscape(title)
	if cyrillicRe.MatchString(title) {
		extra += "&language=bg-BG"
	}
	body, status, err := g.tmdb.Get(g.tmdb.URL("/3/search/tv", extra))
	if err != nil || status != http.StatusOK {
		return ""
	}
	want := normalizeTitle(title)
	wantYear, _ := strconv.Atoi(year)
	for _, elem := range tmdb.Arr(body, "results") {
		show := tmdb.AsObj(elem)
		if show == nil {
			continue
		}
		if normalizeTitle(tmdb.Str(show, "name")) != want && normalizeTitle(tmdb.Str(show, "original_name")) != want {
			continue
		}
		if wantYear > 0 {
			aired := tmdb.Str(show, "first_air_date")
			gotYear := 0
			if len(aired) >= 4 {
				gotYear, _ = strconv.Atoi(aired[:4])
			}
			if gotYear == 0 || gotYear < wantYear-1 || gotYear > wantYear+1 {
				continue
			}
		}
		if id := tmdb.Str(show, "id"); id != "" {
			return id
		}
	}
	return ""
}

var (
	nonAlnumRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	cyrillicRe = regexp.MustCompile(`\p{Cyrillic}`)
)

func normalizeTitle(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "&", " and "))
	return strings.TrimSpace(nonAlnumRe.ReplaceAllString(s, " "))
}
