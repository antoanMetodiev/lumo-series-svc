package series

import (
	"context"
	"net/http"
	"strings"
)

// RecordTitle is the catalog's current title and poster for one TMDB id.
// The JSON keys match the records' own, so i18n.Translator swaps in the
// requested language's title / poster (and adds originalTitle) as usual.
type RecordTitle struct {
	TmdbID       string `json:"tmdbId"`
	Title        string `json:"title"`
	PosterImgURL string `json:"posterImgURL"`
}

// maxTitleIDs caps one request (the lists that ask hold at most a few dozen).
const maxTitleIDs = 200

// FindTitlesByTmdbIDs returns the titles / posters of the given TMDB ids.
func (r *Repository) FindTitlesByTmdbIDs(ctx context.Context, ids []string) ([]RecordTitle, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT DISTINCT ON (tmdb_id) tmdb_id, title, poster_img_url FROM series WHERE tmdb_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	titles := []RecordTitle{}
	for rows.Next() {
		var t RecordTitle
		var poster *string
		if err := rows.Scan(&t.TmdbID, &t.Title, &poster); err != nil {
			return nil, err
		}
		if poster != nil {
			t.PosterImgURL = *poster
		}
		titles = append(titles, t)
	}
	return titles, rows.Err()
}

// getSeriesTitles serves GET /get-series-titles?ids=1,2,3[&lang=bg]: the current
// title and poster of each series, in the visitor's language. Watchlists,
// playlists, likes and last-viewed store a copy of the title from when it
// was saved; they ask this instead, so every entry shows in the language the
// visitor is using now.
func (h *Handlers) getSeriesTitles(w http.ResponseWriter, r *http.Request) {
	var ids []string
	for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" && len(ids) < maxTitleIDs {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		h.tr.WriteJSON(w, r, []RecordTitle{})
		return
	}
	titles, err := h.svc.repo.FindTitlesByTmdbIDs(r.Context(), ids)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, titles)
}
