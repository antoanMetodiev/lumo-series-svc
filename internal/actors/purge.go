package actors

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The owner doesn't want actors without a profile picture in the catalog
// (2026-12-06). New ones are never saved (Repository.Save, addAllCast);
// PurgeWithoutImage removes the ones already there, at every start (cheap
// when there are none): their series_actors links, their translations, then the rows.
// The cache-purge triggers fire for every deleted row (the batcher folds a big
// clean-up into series-all / actors-all).

// Same file in lumo-movies-svc and lumo-series-svc, only the table names differ.
const (
	castTable  = "series_actors"
	titleCol   = "series_id"
	titleTable = "series"
	// purgeLockKey keeps two instances from running it at once.
	purgeLockKey = 7243001
)

// noImageSQL: an actor without a usable picture.
const noImageSQL = "(image_url IS NULL OR btrim(image_url) = '')"

// PurgeResult is what one run removed, plus what it left behind.
type PurgeResult struct {
	Actors, Links, Translations int64
	TitlesWithoutCast           int64
	Examples                    []string // a few titles that now have no cast
}

// PurgeWithoutImage deletes every actor without a profile picture.
func PurgeWithoutImage(ctx context.Context, pool *pgxpool.Pool) (PurgeResult, error) {
	var res PurgeResult
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return res, err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", purgeLockKey).Scan(&locked); err != nil || !locked {
		return res, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", purgeLockKey) //nolint:errcheck

	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		ids := "SELECT id FROM actors WHERE " + noImageSQL
		tag, err := tx.Exec(ctx, "DELETE FROM "+castTable+" WHERE actor_id IN ("+ids+")")
		if err != nil {
			return fmt.Errorf("links: %w", err)
		}
		res.Links = tag.RowsAffected()
		// Translations are keyed by imdb_id: drop them only when no actor
		// with a picture shares that imdb_id. (The table comes from
		// tools/translations-backfill; a fresh database may not have it yet.)
		var hasTranslations bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass('actor_translations') IS NOT NULL").Scan(&hasTranslations); err != nil {
			return err
		}
		if hasTranslations {
			noImage := strings.ReplaceAll(noImageSQL, "image_url", "a.image_url")
			tag, err = tx.Exec(ctx, `DELETE FROM actor_translations t
				WHERE EXISTS (SELECT 1 FROM actors a WHERE a.imdb_id = t.imdb_id AND `+noImage+`)
				AND NOT EXISTS (SELECT 1 FROM actors a WHERE a.imdb_id = t.imdb_id AND NOT `+noImage+`)`)
			if err != nil {
				return fmt.Errorf("translations: %w", err)
			}
			res.Translations = tag.RowsAffected()
		}
		tag, err = tx.Exec(ctx, "DELETE FROM actors WHERE "+noImageSQL)
		if err != nil {
			return fmt.Errorf("actors: %w", err)
		}
		res.Actors = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return res, err
	}

	noCast := "FROM " + titleTable + " t WHERE NOT EXISTS (SELECT 1 FROM " + castTable + " c WHERE c." + titleCol + " = t.id)"
	if err := conn.QueryRow(ctx, "SELECT COUNT(*) "+noCast).Scan(&res.TitlesWithoutCast); err != nil {
		return res, err
	}
	rows, err := conn.Query(ctx, "SELECT t.title || ' (tmdb ' || COALESCE(t.tmdb_id, '?') || ')' "+noCast+" ORDER BY t.created_at DESC NULLS LAST LIMIT 10")
	if err != nil {
		return res, err
	}
	res.Examples, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return res, err
}

// StartPurge runs PurgeWithoutImage once in the background and logs it.
func StartPurge(ctx context.Context, pool *pgxpool.Pool) {
	go func() {
		res, err := PurgeWithoutImage(context.WithoutCancel(ctx), pool)
		if err != nil {
			log.Printf("actors purge (no image): %v", err)
			return
		}
		log.Printf("actors purge (no image): removed %d actors, %d cast links, %d translations; %d %s have no cast; newest: %s",
			res.Actors, res.Links, res.Translations, res.TitlesWithoutCast, titleTable, strings.Join(res.Examples, "; "))
	}()
}
