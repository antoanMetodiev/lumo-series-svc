package series

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// RecordFacts is a title's "Facts" panel from TMDB (title_facts, filled by
// tools/translations-backfill): original title and language, budget and
// revenue, homepage and social pages, featured crew ([{id, name, jobs}])
// and, for series, networks.
type RecordFacts struct {
	OriginalTitle    *string         `json:"originalTitle"`
	OriginalLanguage *string         `json:"originalLanguage"`
	Budget           *int64          `json:"budget"`
	Revenue          *int64          `json:"revenue"`
	Homepage         *string         `json:"homepage"`
	ImdbID           *string         `json:"imdbId"`
	WikidataID       *string         `json:"wikidataId"`
	FacebookID       *string         `json:"facebookId"`
	InstagramID      *string         `json:"instagramId"`
	TwitterID        *string         `json:"twitterId"`
	TiktokID         *string         `json:"tiktokId"`
	YoutubeID        *string         `json:"youtubeId"`
	Crew             json.RawMessage `json:"crew"`
	Networks         json.RawMessage `json:"networks"`
}

// FindFacts returns a title's facts, or nil when there are none (yet).
func (r *Repository) FindFacts(ctx context.Context, tmdbID string) (*RecordFacts, error) {
	var f RecordFacts
	var crew, networks []byte
	err := r.pool.QueryRow(ctx, `
		SELECT original_title, original_language, budget, revenue, homepage, imdb_id, wikidata_id,
		       facebook_id, instagram_id, twitter_id, tiktok_id, youtube_id, crew, networks
		FROM title_facts WHERE kind = 'tv' AND tmdb_id = $1`, tmdbID).
		Scan(&f.OriginalTitle, &f.OriginalLanguage, &f.Budget, &f.Revenue, &f.Homepage, &f.ImdbID, &f.WikidataID,
			&f.FacebookID, &f.InstagramID, &f.TwitterID, &f.TiktokID, &f.YoutubeID, &crew, &networks)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.Crew, f.Networks = crew, networks
	return &f, nil
}

// getSeriesFacts serves GET /get-series-facts?tmdbId=… — the details page's facts
// panel. JSON null when the title has none yet.
func (h *Handlers) getSeriesFacts(w http.ResponseWriter, r *http.Request) {
	facts, err := h.svc.repo.FindFacts(r.Context(), r.URL.Query().Get("tmdbId"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, facts)
}
