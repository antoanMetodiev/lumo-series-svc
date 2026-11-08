// Package i18n swaps in TMDB translations (Bulgarian, Greek, Spanish) for
// titles, descriptions, taglines — and the language's own poster, backdrop,
// logo and trailer where TMDB has one — in any JSON response, when the request
// asks for one with ?lang=bg|el|es (the gateway forwards the visitor's
// language). The records keep English in their own columns; translations
// live in title_translations (+ episode_translations for series), filled by
// tools/translations-backfill and by the generators for new titles.
//
// It works on the encoded response rather than on each endpoint's own
// structs: every object that has a "title" and a TMDB id ("tmdbId", or
// "movieId" on trending rows) gets its translation, and keeps the English
// title in a new "originalTitle" field — so all the list, detail, search and
// trending endpoints are covered by one call. A missing translation (or a
// NULL field) leaves the English text as it is.
//
// The same file lives in lumo-movies-svc (kind "movie") and lumo-series-svc
// (kind "tv", which also translates "allEpisodes").
//
// Actors (castList entries and the single-actor endpoint) get their name,
// biography and place of birth from actor_translations the same way.
package i18n

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Translator reads one database's translations for one kind of record.
type Translator struct {
	pool *pgxpool.Pool
	kind string // "movie" or "tv"
}

func New(pool *pgxpool.Pool, kind string) *Translator {
	return &Translator{pool: pool, kind: kind}
}

// IsLocale reports whether lang is a language translations exist for.
// English is the records' own language, so it isn't one.
func IsLocale(lang string) bool {
	return lang == "bg" || lang == "el" || lang == "es"
}

// WriteJSON encodes v like a plain JSON response, translated into the
// request's ?lang when there is one. A translation failure is logged and the
// English response is sent — never an error for the visitor.
func (t *Translator) WriteJSON(w http.ResponseWriter, r *http.Request, v any) {
	w.Header().Set("Content-Type", "application/json")
	lang := r.URL.Query().Get("lang")
	if t == nil || !IsLocale(lang) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			log.Printf("i18n.WriteJSON: %v", err)
		}
		return
	}

	localized, err := t.Localize(r.Context(), lang, v)
	if err != nil {
		log.Printf("i18n: translating to %s failed, sending English: %v", lang, err)
		localized = v
	}
	if err := json.NewEncoder(w).Encode(localized); err != nil {
		log.Printf("i18n.WriteJSON: %v", err)
	}
}

type titleText struct {
	title, description, specialText *string
	poster, backdrop, logo, trailer *string
}

type episodeKey struct{ season, episode string }

type episodeText struct {
	title, description *string
}

// Localize returns v re-shaped as generic JSON with the translations applied.
func (t *Translator) Localize(ctx context.Context, lang string, v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber() // keep numbers exactly as they were
	var doc any
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}

	var records, actors []map[string]any
	collect(doc, &records, &actors)
	if len(actors) > 0 {
		if err := t.localizeActors(ctx, lang, actors); err != nil {
			return nil, err
		}
	}
	if len(records) == 0 {
		return doc, nil
	}

	ids := make([]string, 0, len(records))
	seen := map[string]bool{}
	for _, record := range records {
		if id := tmdbID(record); !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	texts, err := t.titles(ctx, lang, ids)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		text, ok := texts[tmdbID(record)]
		if !ok {
			continue
		}
		if text.title != nil {
			record["originalTitle"] = record["title"]
			record["title"] = *text.title
		}
		if _, has := record["description"]; has && text.description != nil {
			record["description"] = *text.description
		}
		if _, has := record["specialText"]; has && text.specialText != nil {
			record["specialText"] = *text.specialText
		}
		// The language's own artwork / trailer, where TMDB has one.
		replaceIfPresent(record, "posterImgURL", text.poster)
		replaceIfPresent(record, "posterURL", text.poster)
		replaceIfPresent(record, "backgroundImg_URL", text.backdrop)
		replaceIfPresent(record, "logoURL", fullImageURL(text.logo))
		replaceIfPresent(record, "trailerURL", text.trailer)
		replaceIfPresent(record, "trailerVideoURL", text.trailer)
	}

	if t.kind == "tv" {
		for _, record := range records {
			if episodes, ok := record["allEpisodes"].([]any); ok && len(episodes) > 0 {
				if err := t.localizeEpisodes(ctx, lang, tmdbID(record), episodes); err != nil {
					return nil, err
				}
			}
		}
	}
	return doc, nil
}

// replaceIfPresent overwrites an existing field with a translation's value.
func replaceIfPresent(record map[string]any, key string, value *string) {
	if _, has := record[key]; has && value != nil {
		record[key] = *value
	}
}

// fullImageURL turns a TMDB image path into the full URL — the trending rows'
// logoURL is stored (and used by the clients) as one, unlike posters.
func fullImageURL(path *string) *string {
	if path == nil || !strings.HasPrefix(*path, "/") {
		return path
	}
	full := "https://image.tmdb.org/t/p/original" + *path
	return &full
}

// collect finds every object that looks like a movie / series record, and
// every actor (a castList entry or a single actor: nameInRealLife + imdbId).
func collect(node any, out, actors *[]map[string]any) {
	switch value := node.(type) {
	case map[string]any:
		if _, hasTitle := value["title"].(string); hasTitle && tmdbID(value) != "" {
			*out = append(*out, value)
		}
		if _, hasName := value["nameInRealLife"].(string); hasName {
			if id, ok := value["imdbId"].(string); ok && id != "" {
				*actors = append(*actors, value)
			}
		}
		for _, child := range value {
			collect(child, out, actors)
		}
	case []any:
		for _, child := range value {
			collect(child, out, actors)
		}
	}
}

// localizeActors swaps in each actor's translated name, biography and place
// of birth from actor_translations (filled by tools/translations-backfill),
// keeping the English name in "originalName". No table yet, or no row for an
// actor, leaves the English text.
func (t *Translator) localizeActors(ctx context.Context, lang string, actors []map[string]any) error {
	ids := make([]string, 0, len(actors))
	seen := map[string]bool{}
	for _, actor := range actors {
		if id := actor["imdbId"].(string); !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	rows, err := t.pool.Query(ctx,
		`SELECT imdb_id, name, biography, place_of_birth FROM actor_translations
		 WHERE locale = $1 AND imdb_id = ANY($2)`, lang, ids)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" { // undefined_table
			return nil
		}
		return err
	}
	defer rows.Close()

	type actorText struct{ name, biography, placeOfBirth *string }
	texts := map[string]actorText{}
	for rows.Next() {
		var id string
		var text actorText
		if err := rows.Scan(&id, &text.name, &text.biography, &text.placeOfBirth); err != nil {
			return err
		}
		texts[id] = text
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, actor := range actors {
		text, ok := texts[actor["imdbId"].(string)]
		if !ok {
			continue
		}
		if text.name != nil {
			actor["originalName"] = actor["nameInRealLife"]
			actor["nameInRealLife"] = *text.name
		}
		replaceIfPresent(actor, "biography", text.biography)
		replaceIfPresent(actor, "placeOfBirth", text.placeOfBirth)
	}
	return nil
}

func tmdbID(record map[string]any) string {
	if id, ok := record["tmdbId"].(string); ok && id != "" {
		return id
	}
	if id, ok := record["movieId"].(string); ok && id != "" {
		return id
	}
	if id, ok := record["seriesId"].(string); ok && id != "" {
		return id
	}
	return ""
}

func (t *Translator) titles(ctx context.Context, lang string, ids []string) (map[string]titleText, error) {
	rows, err := t.pool.Query(ctx,
		`SELECT tmdb_id, title, description, special_text, poster_img_url, background_img_url, logo_url, trailer_url FROM title_translations
		 WHERE kind = $1 AND locale = $2 AND tmdb_id = ANY($3)`, t.kind, lang, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	texts := map[string]titleText{}
	for rows.Next() {
		var id string
		var text titleText
		if err := rows.Scan(&id, &text.title, &text.description, &text.specialText, &text.poster, &text.backdrop, &text.logo, &text.trailer); err != nil {
			return nil, err
		}
		texts[id] = text
	}
	return texts, rows.Err()
}

func (t *Translator) localizeEpisodes(ctx context.Context, lang, seriesID string, episodes []any) error {
	rows, err := t.pool.Query(ctx,
		`SELECT season, episode, title, description FROM episode_translations
		 WHERE series_tmdb_id = $1 AND locale = $2`, seriesID, lang)
	if err != nil {
		return err
	}
	defer rows.Close()

	texts := map[episodeKey]episodeText{}
	for rows.Next() {
		var key episodeKey
		var text episodeText
		if err := rows.Scan(&key.season, &key.episode, &text.title, &text.description); err != nil {
			return err
		}
		texts[key] = text
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, node := range episodes {
		episode, ok := node.(map[string]any)
		if !ok {
			continue
		}
		season, _ := episode["season"].(string)
		number, _ := episode["episodeNumber"].(string)
		text, ok := texts[episodeKey{season, number}]
		if !ok {
			continue
		}
		if text.title != nil {
			episode["originalEpisodeTitle"] = episode["episodeTitle"]
			episode["episodeTitle"] = *text.title
		}
		if text.description != nil {
			episode["description"] = *text.description
		}
	}
	return nil
}
