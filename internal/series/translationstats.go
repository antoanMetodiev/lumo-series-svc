package series

import (
	"context"
	"net/http"
	"time"
)

// Title-translation stats for the site admin's /admin/actors page (my-app
// app/api/admin/actor-translations; "/admin" is protected):
//
//	GET /admin/translation-stats → TranslationStats
//
// title_translations / episode_translations are filled by
// tools/translations-backfill (PM2 sync) and internal/enrich at insert time.
// updated_at is the row's last write, so 24h / 7d are "written lately".
// This file is the same in lumo-movies-svc and lumo-series-svc except for
// the constants just below.
const (
	statsCatalogTable = "series"
	statsKind         = "tv"
	statsHasEpisodes  = true
	statsHasBgAudio   = false
)

type TranslationStats struct {
	Titles   int                `json:"titles"` // distinct TMDB ids in the catalog
	Locales  []TitleLocaleStats `json:"locales"`
	Episodes *EpisodeStats      `json:"episodes,omitempty"`
	BgAudio  *int               `json:"bgAudio,omitempty"` // movies flagged has_bg_audio
	Checked  time.Time          `json:"checked"`
}

type TitleLocaleStats struct {
	Locale       string `json:"locale"`
	Titles       int    `json:"titles"`
	Descriptions int    `json:"descriptions"`
	Posters      int    `json:"posters"`
	Logos        int    `json:"logos"`
	Trailers     int    `json:"trailers"`
	Last24h      int    `json:"last24h"`
	Last7d       int    `json:"last7d"`
}

type EpisodeStats struct {
	Episodes int                  `json:"episodes"`
	Locales  []EpisodeLocaleStats `json:"locales"`
}

type EpisodeLocaleStats struct {
	Locale       string `json:"locale"`
	Titles       int    `json:"titles"`
	Descriptions int    `json:"descriptions"`
	Last24h      int    `json:"last24h"`
	Last7d       int    `json:"last7d"`
}

func (t *Takedown) tableExists(ctx context.Context, name string) (bool, error) {
	var exists bool
	err := t.pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists)
	return exists, err
}

func (t *Takedown) TranslationStats(ctx context.Context) (TranslationStats, error) {
	stats := TranslationStats{Checked: time.Now().UTC(), Locales: []TitleLocaleStats{}}
	if err := t.pool.QueryRow(ctx, `SELECT count(DISTINCT tmdb_id) FROM `+statsCatalogTable).Scan(&stats.Titles); err != nil {
		return stats, err
	}

	if ok, err := t.tableExists(ctx, "title_translations"); err != nil {
		return stats, err
	} else if ok {
		rows, err := t.pool.Query(ctx, `
			SELECT locale, count(title), count(description), count(poster_img_url), count(logo_url), count(trailer_url),
			       count(*) FILTER (WHERE title IS NOT NULL AND updated_at > now() - interval '24 hours'),
			       count(*) FILTER (WHERE title IS NOT NULL AND updated_at > now() - interval '7 days')
			FROM title_translations WHERE kind = $1 GROUP BY locale ORDER BY locale`, statsKind)
		if err != nil {
			return stats, err
		}
		for rows.Next() {
			var l TitleLocaleStats
			if err := rows.Scan(&l.Locale, &l.Titles, &l.Descriptions, &l.Posters, &l.Logos, &l.Trailers, &l.Last24h, &l.Last7d); err != nil {
				rows.Close()
				return stats, err
			}
			stats.Locales = append(stats.Locales, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return stats, err
		}
	}

	if statsHasEpisodes {
		ep := &EpisodeStats{Locales: []EpisodeLocaleStats{}}
		if err := t.pool.QueryRow(ctx, `SELECT count(*) FROM episodes`).Scan(&ep.Episodes); err != nil {
			return stats, err
		}
		if ok, err := t.tableExists(ctx, "episode_translations"); err != nil {
			return stats, err
		} else if ok {
			rows, err := t.pool.Query(ctx, `
				SELECT locale, count(title), count(description),
				       count(*) FILTER (WHERE title IS NOT NULL AND updated_at > now() - interval '24 hours'),
				       count(*) FILTER (WHERE title IS NOT NULL AND updated_at > now() - interval '7 days')
				FROM episode_translations GROUP BY locale ORDER BY locale`)
			if err != nil {
				return stats, err
			}
			for rows.Next() {
				var l EpisodeLocaleStats
				if err := rows.Scan(&l.Locale, &l.Titles, &l.Descriptions, &l.Last24h, &l.Last7d); err != nil {
					rows.Close()
					return stats, err
				}
				ep.Locales = append(ep.Locales, l)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return stats, err
			}
		}
		stats.Episodes = ep
	}

	if statsHasBgAudio {
		var n int
		if err := t.pool.QueryRow(ctx, `SELECT count(DISTINCT tmdb_id) FROM movies WHERE has_bg_audio`).Scan(&n); err != nil {
			return stats, err
		}
		stats.BgAudio = &n
	}
	return stats, nil
}

func (t *Takedown) translationStats(w http.ResponseWriter, r *http.Request) {
	stats, err := t.TranslationStats(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, stats)
}
