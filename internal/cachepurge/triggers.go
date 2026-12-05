// Package cachepurge keeps the site's edge cache (Cloudflare, see my-app's
// lib/edge-cache.ts) in step with the catalog: whenever a row the site shows
// changes — a movie or series added / removed / edited, BG audio attached,
// episodes, images, cast, translations, facts, trending — Postgres itself
// sends a NOTIFY with the cache tags that row feeds, this package listens,
// batches them and asks the site to purge those tags at Cloudflare.
//
// Triggers rather than calls in the code: the catalog is written by this
// service, the generators, the scrapers on the home PC and the translation
// backfill, and a trigger sees every one of them.
//
// This package is identical in lumo-movies-svc and lumo-series-svc (like
// errtrack); the SQL guards every table with to_regclass, so each database
// gets the triggers for the tables it has.
package cachepurge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Channel is the NOTIFY channel the triggers send on.
const Channel = "cache_purge"

// Version names the trigger SQL below. Install skips the work (and the table
// locks DROP/CREATE TRIGGER take) when the database already has this one;
// bump it whenever the SQL changes.
const Version = "2026-12-05.1"

// Tags, as my-app's cacheTags() hands them out:
//
//	m:<tmdb> / s:<tmdb>   one movie's / series' details and facts
//	movies / series       listings, search, trending, counts, titles
//	movies-all / ...      everything of that kind (sent on overflow)
//	a:<imdb>              one actor's page and filmography
//	actors                actor suggestions, sitemap actor ids
//	actors-all            every actor read (sent on overflow)
//
// Since 2026-12-05 the lists are purged only when a row is added or
// removed, or a column a list card shows changes (cardColumns): a scraper
// saving subtitles or players used to wipe every cached listing ~every
// 3 minutes. Likewise actors: one actor's row, translation or credits purge
// that actor (a:<imdb>), no longer every actor page at once.
const functionSQL = `
CREATE OR REPLACE FUNCTION cache_purge_notify() RETURNS trigger
LANGUAGE plpgsql AS $fn$
DECLARE
	j      jsonb;
	tags   text[] := '{}';
	tmdb   text;
	kind   text;
	list   text;
	imdb   text;
	-- whether an UPDATE touched what list cards / actor suggestions show
	card_changed boolean := true;
	name_changed boolean := true;
BEGIN
	IF TG_OP = 'UPDATE' THEN
		card_changed := EXISTS (
			SELECT 1 FROM unnest(ARRAY[` + cardColumns + `]) AS c(col)
			WHERE to_jsonb(NEW)->c.col IS DISTINCT FROM to_jsonb(OLD)->c.col);
		name_changed := (to_jsonb(NEW)->'name_in_real_life') IS DISTINCT FROM (to_jsonb(OLD)->'name_in_real_life')
			OR (to_jsonb(NEW)->'imdb_id') IS DISTINCT FROM (to_jsonb(OLD)->'imdb_id');
	END IF;
	-- NEW for INSERT, OLD for DELETE, both for UPDATE (a changed tmdb_id
	-- purges the old id too). Rows are read as jsonb so one function fits
	-- every table without naming columns a table doesn't have.
	FOREACH j IN ARRAY ARRAY[
		CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END,
		CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END
	] LOOP
		CONTINUE WHEN j IS NULL;
		tmdb := NULL;
		imdb := NULL;
		kind := TG_ARGV[0];
		list := CASE kind WHEN 'm' THEN 'movies' ELSE 'series' END;
		CASE TG_TABLE_NAME
		WHEN 'movies', 'series' THEN
			tmdb := j->>'tmdb_id';
			IF card_changed THEN tags := tags || list; END IF;
		WHEN 'movies_images', 'movies_actors' THEN
			SELECT m.tmdb_id INTO tmdb FROM movies m WHERE m.id = (j->>'movie_id')::uuid;
			IF TG_TABLE_NAME = 'movies_actors' THEN
				-- the actor's filmography changed
				SELECT a.imdb_id INTO imdb FROM actors a WHERE a.id = (j->>'actor_id')::uuid;
				IF imdb ~ '^nm[0-9]{1,12}$' THEN tags := tags || ('a:' || imdb); END IF;
			END IF;
		WHEN 'series_images', 'series_actors', 'episodes' THEN
			SELECT s.tmdb_id INTO tmdb FROM series s WHERE s.id = (j->>'series_id')::uuid;
			IF TG_TABLE_NAME = 'series_actors' THEN
				SELECT a.imdb_id INTO imdb FROM actors a WHERE a.id = (j->>'actor_id')::uuid;
				IF imdb ~ '^nm[0-9]{1,12}$' THEN tags := tags || ('a:' || imdb); END IF;
			END IF;
		WHEN 'episode_translations' THEN
			tmdb := j->>'series_tmdb_id';
		WHEN 'title_translations', 'title_facts' THEN
			-- one table for both kinds; the row says which
			IF j->>'kind' = 'tv' THEN kind := 's'; list := 'series'; ELSE kind := 'm'; list := 'movies'; END IF;
			tmdb := j->>'tmdb_id';
			IF TG_TABLE_NAME = 'title_translations' THEN tags := tags || list; END IF;
		WHEN 'actors', 'actor_translations' THEN
			imdb := j->>'imdb_id';
			IF imdb ~ '^nm[0-9]{1,12}$' THEN tags := tags || ('a:' || imdb); END IF;
			-- suggestions search actors by name: a new, removed or renamed actor
			-- (a translated name only refreshes with the suggestions' TTL)
			IF TG_TABLE_NAME = 'actors' AND name_changed THEN tags := tags || 'actors'::text; END IF;
		ELSE
			-- trending_movies / trending_series and anything else: the lists
			tags := tags || list;
		END CASE;
		IF tmdb IS NOT NULL AND tmdb <> '' THEN
			tags := tags || (kind || ':' || tmdb);
		END IF;
	END LOOP;
	IF array_length(tags, 1) > 0 THEN
		-- pg_notify folds identical payloads within one transaction
		PERFORM pg_notify('` + Channel + `', array_to_string(ARRAY(SELECT DISTINCT unnest(tags) ORDER BY 1), ','));
	END IF;
	RETURN NULL;
END
$fn$;
`

// cardColumns are the movies / series columns the list cards (discover,
// search, trending) show: a change to any other column (subtitles, players,
// trailer, description…) purges the title's own page only.
const cardColumns = `'title', 'poster_img_url', 'release_date', 'video_url', 'tmdb_id', 'tmdb_rating', 'genres', 'special_text', 'has_bg_audio'`

// table is one table to watch: the kind its rows belong to ('m' / 's'),
// and the bookkeeping columns whose changes the site never shows (an UPDATE
// that touches only those doesn't purge anything).
type table struct {
	name   string
	kind   string
	ignore []string
}

var tables = []table{
	{"movies", "m", []string{"version", "subtitle_checked_by"}},
	{"movies_images", "m", []string{"version"}},
	{"movies_actors", "m", nil},
	{"trending_movies", "m", []string{"version"}},
	{"series", "s", []string{"version", "subtitle_checked_by"}},
	{"series_images", "s", []string{"version"}},
	{"series_actors", "s", nil},
	{"episodes", "s", []string{"version", "subtitle_checked_by"}},
	{"episode_translations", "s", []string{"updated_at"}},
	{"trending_series", "s", nil},
	// kind comes from the row (kind = 'movie' / 'tv'); the arg is a default
	{"title_translations", "m", []string{"updated_at", "media_checked"}},
	{"title_facts", "m", []string{"updated_at", "checked_at"}},
	{"actors", "m", []string{"version"}},
	{"actor_translations", "m", []string{"updated_at"}},
}

// TriggerName is the trigger's name on every watched table.
const TriggerName = "cache_purge_trg"

// InstallSQL is the whole idempotent install, for one database.
func InstallSQL() string {
	var b strings.Builder
	b.WriteString(functionSQL)
	for _, t := range tables {
		when := "true"
		if len(t.ignore) > 0 {
			cols := "'{" + strings.Join(t.ignore, ",") + "}'::text[]"
			// UPDATE only: what the site shows changed (ignoring bookkeeping)
			when = fmt.Sprintf("(to_jsonb(OLD) - %s) IS DISTINCT FROM (to_jsonb(NEW) - %s)", cols, cols)
		}
		fmt.Fprintf(&b, `
DO $do$ BEGIN
	IF to_regclass('public.%[1]s') IS NOT NULL THEN
		DROP TRIGGER IF EXISTS %[2]s_ins ON public.%[1]s;
		DROP TRIGGER IF EXISTS %[2]s_upd ON public.%[1]s;
		CREATE TRIGGER %[2]s_ins AFTER INSERT OR DELETE ON public.%[1]s
			FOR EACH ROW EXECUTE FUNCTION cache_purge_notify('%[3]s');
		CREATE TRIGGER %[2]s_upd AFTER UPDATE ON public.%[1]s
			FOR EACH ROW WHEN (%[4]s) EXECUTE FUNCTION cache_purge_notify('%[3]s');
	END IF;
END $do$;
`, t.name, TriggerName, t.kind, when)
	}
	fmt.Fprintf(&b, `
CREATE OR REPLACE FUNCTION cache_purge_version() RETURNS text LANGUAGE sql IMMUTABLE AS $v$ SELECT '%s'::text $v$;
`, Version)
	return b.String()
}

// UninstallSQL removes everything Install adds (for a rollback by hand).
func UninstallSQL() string {
	var b strings.Builder
	for _, t := range tables {
		fmt.Fprintf(&b, `
DO $do$ BEGIN
	IF to_regclass('public.%[1]s') IS NOT NULL THEN
		DROP TRIGGER IF EXISTS %[2]s_ins ON public.%[1]s;
		DROP TRIGGER IF EXISTS %[2]s_upd ON public.%[1]s;
	END IF;
END $do$;
`, t.name, TriggerName)
	}
	b.WriteString("DROP FUNCTION IF EXISTS cache_purge_notify(); DROP FUNCTION IF EXISTS cache_purge_version();\n")
	return b.String()
}

// Install puts the triggers in place unless this Version is already there.
// One transaction with a short lock_timeout: on a busy table it gives up
// (and the next start tries again) rather than stall the catalog. Reports
// whether it installed anything.
func Install(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var have string
	if err := pool.QueryRow(ctx, `SELECT coalesce((SELECT prosrc FROM pg_proc WHERE proname = 'cache_purge_version' LIMIT 1), '')`).Scan(&have); err != nil {
		return false, err
	}
	if strings.Contains(have, "'"+Version+"'") {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '5s'"); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, InstallSQL()); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
