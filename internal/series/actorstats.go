package series

import (
	"context"
	"net/http"
	"time"
)

// ActorTranslationStats backs the site admin's "Actors · translations"
// panel (my-app app/api/admin/actor-translations, which checks the admin and
// calls this with the internal service secret — "/admin" is protected):
//
//	GET /admin/actor-translation-stats → ActorTranslationStats
//
// actor_translations is filled by tools/translations-backfill (PM2) and by
// internal/enrich at insert time; it has one row per (imdb_id, locale).
// "Done" for a locale means a row with a name. updated_at is when the row was
// last written, so the 24h / 7d counts are "translated (or redone) lately".
type ActorTranslationStats struct {
	Actors   int                 `json:"actors"` // distinct IMDb ids in actors
	Locales  []ActorLocaleStats  `json:"locales"`
	Complete ActorLocaleProgress `json:"complete"` // has every locale in actorLocales
	Checked  time.Time           `json:"checked"`
}

type ActorLocaleProgress struct {
	Done    int `json:"done"`
	Last24h int `json:"last24h"`
	Last7d  int `json:"last7d"`
}

type ActorLocaleStats struct {
	Locale        string `json:"locale"`
	Biographies   int    `json:"biographies"`
	PlacesOfBirth int    `json:"placesOfBirth"`
	ActorLocaleProgress
}

// actorLocales are the locales the "translated" count requires.
var actorLocales = []string{"bg"}

func (t *Takedown) ActorTranslationStats(ctx context.Context) (ActorTranslationStats, error) {
	stats := ActorTranslationStats{Checked: time.Now().UTC(), Locales: []ActorLocaleStats{}}
	if err := t.pool.QueryRow(ctx, `SELECT count(DISTINCT NULLIF(imdb_id, '')) FROM actors`).Scan(&stats.Actors); err != nil {
		return stats, err
	}
	var exists bool
	if err := t.pool.QueryRow(ctx, `SELECT to_regclass('actor_translations') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return stats, err
	}

	rows, err := t.pool.Query(ctx, `
		SELECT locale,
		       count(*) FILTER (WHERE name IS NOT NULL),
		       count(*) FILTER (WHERE name IS NOT NULL AND updated_at > now() - interval '24 hours'),
		       count(*) FILTER (WHERE name IS NOT NULL AND updated_at > now() - interval '7 days'),
		       count(biography), count(place_of_birth)
		FROM actor_translations GROUP BY locale ORDER BY locale`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var l ActorLocaleStats
		if err := rows.Scan(&l.Locale, &l.Done, &l.Last24h, &l.Last7d, &l.Biographies, &l.PlacesOfBirth); err != nil {
			return stats, err
		}
		stats.Locales = append(stats.Locales, l)
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}

	// An actor counts once every locale in actorLocales has a name; "when" is the
	// latest of those rows (the moment it became complete).
	err = t.pool.QueryRow(ctx, `
		WITH complete AS (
			SELECT imdb_id, max(updated_at) AS at
			FROM actor_translations
			WHERE locale = ANY($1) AND name IS NOT NULL
			GROUP BY imdb_id
			HAVING count(DISTINCT locale) = cardinality($1::text[])
		)
		SELECT count(*),
		       count(*) FILTER (WHERE at > now() - interval '24 hours'),
		       count(*) FILTER (WHERE at > now() - interval '7 days')
		FROM complete`, actorLocales).Scan(&stats.Complete.Done, &stats.Complete.Last24h, &stats.Complete.Last7d)
	return stats, err
}

func (t *Takedown) actorTranslationStats(w http.ResponseWriter, r *http.Request) {
	stats, err := t.ActorTranslationStats(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, stats)
}
