// Package dbindex keeps the catalog database's indexes the way the queries
// need them, at service start: it creates the missing ones, rebuilds any a
// failed earlier attempt left invalid, drops the ones nothing can use, and
// removes duplicate foreign keys left over from the Java/Hibernate days.
//
// Why at start instead of by hand: the databases have no migration tooling,
// and the services already create their own tables the same way
// (blocklist.EnsureTable, cachepurge.Install). Everything here is
// idempotent, so after the first run a start only does a few catalog reads.
//
// The same file sits in lumo-movies-svc and lumo-series-svc (change one, copy
// it to the other); each service picks its plan, Movies or Series.
//
// Indexes are built CONCURRENTLY, so reads and writes go on during the build.
// That can't run inside a transaction, so every step runs on one dedicated
// connection that holds an advisory lock — during a Render deploy the old
// and the new instance both start this, and only one must do the work.
//
// The audit behind this plan (2026-12-03, EXPLAIN ANALYZE against both
// databases) is summed up next to each step.
package dbindex

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Step is one thing to make true. Exactly one of the fields after Table is set.
type Step struct {
	// Table the step is about; the step is skipped when the database
	// doesn't have it (the movie tables only exist in the movies database).
	Table string

	// Index is created when missing (and rebuilt when invalid) with
	// CREATE INDEX CONCURRENTLY <Index> ON <Table> <Def>.
	Index string
	Def   string

	// DropIndex is dropped when present.
	DropIndex string

	// DropDuplicateFK is dropped only while another foreign key on Table
	// has the very same definition, so the reference is never left unchecked.
	DropDuplicateFK string

	// Extension is created when missing (no Table needed). A failure is only
	// logged: a managed Postgres may not allow it.
	Extension string
}

// Shared by both databases.
var common = []Step{
	// Per-query timing stats (pg_stat_statements view), to find the slow
	// queries from real traffic instead of guessing. Aiven preloads it.
	{Extension: "pg_stat_statements"},
	// Search in the Bulgarian titles: "contains" (ILIKE '%x%') was a full scan
	// of every translation on every search. Trigram GIN serves it.
	{Table: "title_translations", Index: "title_translations_title_trgm", Def: "USING gin (title gin_trgm_ops)"},
	// Actor suggestions and the discover actor filter: a full scan of every
	// actor (48k in the movies database, 93 ms).
	{Table: "actors", Index: "actors_name_trgm", Def: "USING gin (name_in_real_life gin_trgm_ops)"},
	// A btree on lower(title) / lower(name) can never serve a "contains"
	// search, and nothing searches translated actor names: both had 0 scans.
	{Table: "title_translations", DropIndex: "title_translations_title_lower_idx"},
	{Table: "actor_translations", DropIndex: "actor_translations_name_lower_idx"},
	// Search by description (internal/semantic, 2026-12-06): nearest titles by
	// cosine distance. internal/semantic creates it with the table too.
	{Table: "title_embeddings", Index: "title_embeddings_hnsw", Def: "USING hnsw (embedding vector_cosine_ops)"},
}

// Movies is lumo-movies-svc's plan.
var Movies = append(append([]Step{}, common...),
	// Title search (already there; listed so a fresh database gets it too).
	// It had 0 scans only because the query's OR with a subquery ruled it
	// out — the query is now a UNION that can use it.
	Step{Table: "movies", Index: "movies_title_index", Def: "USING gin (title gin_trgm_ops)"},
	// The subtitle scraper asks for unchecked movies every 5 s; each ask was
	// a full scan. Only unchecked rows are in this index, so it stays tiny.
	Step{Table: "movies", Index: "movies_unchecked_idx", Def: "(created_at) WHERE players_checked = false AND tmdb_id IS NOT NULL"},
	// Hibernate left every movies_actors foreign key twice, so each insert
	// checked each reference twice. The named twins stay.
	Step{Table: "movies_actors", DropDuplicateFK: "fklexe564x1fi4ssje5wcuii3v2"},
	Step{Table: "movies_actors", DropDuplicateFK: "fko40lc9yirox8um5poaxhw6ak0"},
)

// Series is lumo-series-svc's plan.
var Series = append(append([]Step{}, common...),
	// Title search on lower(title) (already there; see Movies).
	Step{Table: "series", Index: "idx_series_title_trgm", Def: "USING gin (lower((title)::text) gin_trgm_ops)"},
	// The subtitle scraper asks for unchecked episodes every 5 s: a full scan
	// of all ~40k episodes each time (2.5 billion rows read so far).
	Step{Table: "episodes", Index: "episodes_unchecked_idx", Def: "(series_id) WHERE players_checked = false"},
	// The scraper's "recently aired" recheck, a full scan too.
	Step{Table: "episodes", Index: "episodes_air_date_idx", Def: "(air_date) WHERE air_date IS NOT NULL"},
)

// lockKey is this package's advisory lock (any constant both services share).
const lockKey int64 = 0x6462696e646578 // "dbindex"

// Result says what Ensure did, for logs and tests.
type Result struct {
	Created, Rebuilt, Dropped, Skipped []string
	Failed                             map[string]error
}

// Ensure applies plan. It returns early with locked=false when another
// instance holds the lock (that one does the work).
func Ensure(ctx context.Context, pool *pgxpool.Pool, plan []Step) (Result, bool, error) {
	res := Result{Failed: map[string]error{}}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return res, false, err
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", lockKey).Scan(&locked); err != nil {
		return res, false, err
	}
	if !locked {
		return res, false, nil
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockKey) //nolint:errcheck

	// Wait at most 5 s for a table lock; a busy table is tried again at the
	// next start rather than stalling traffic behind us. No statement cap: a
	// concurrent build may take a while and blocks nobody.
	if _, err := conn.Exec(ctx, "SET lock_timeout = '5s'; SET statement_timeout = 0"); err != nil {
		return res, true, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "RESET lock_timeout; RESET statement_timeout") //nolint:errcheck

	exec := func(name, sql string) bool {
		if _, err := conn.Exec(ctx, sql); err != nil {
			res.Failed[name] = err
			return false
		}
		return true
	}

	for _, s := range plan {
		if s.Extension != "" {
			var have bool
			if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = $1)", s.Extension).Scan(&have); err != nil {
				res.Failed[s.Extension] = err
				continue
			}
			if have {
				res.Skipped = append(res.Skipped, s.Extension)
			} else if exec(s.Extension, fmt.Sprintf("CREATE EXTENSION IF NOT EXISTS %s", s.Extension)) {
				res.Created = append(res.Created, s.Extension)
			}
			continue
		}

		var tableExists bool
		if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+s.Table).Scan(&tableExists); err != nil {
			res.Failed[s.Table] = err
			continue
		}

		switch {
		case s.Index != "":
			if !tableExists {
				res.Skipped = append(res.Skipped, s.Index)
				continue
			}
			valid, exists, err := indexState(ctx, conn, s.Index)
			if err != nil {
				res.Failed[s.Index] = err
				continue
			}
			if exists && valid {
				res.Skipped = append(res.Skipped, s.Index)
				continue
			}
			if exists { // a failed concurrent build leaves an INVALID index behind
				if !exec(s.Index, fmt.Sprintf("DROP INDEX CONCURRENTLY IF EXISTS public.%s", s.Index)) {
					continue
				}
			}
			if exec(s.Index, fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON public.%s %s", s.Index, s.Table, s.Def)) {
				if exists {
					res.Rebuilt = append(res.Rebuilt, s.Index)
				} else {
					res.Created = append(res.Created, s.Index)
				}
			}

		case s.DropIndex != "":
			_, exists, err := indexState(ctx, conn, s.DropIndex)
			if err != nil {
				res.Failed[s.DropIndex] = err
				continue
			}
			if !exists {
				res.Skipped = append(res.Skipped, s.DropIndex)
				continue
			}
			if exec(s.DropIndex, fmt.Sprintf("DROP INDEX CONCURRENTLY IF EXISTS public.%s", s.DropIndex)) {
				res.Dropped = append(res.Dropped, s.DropIndex)
			}

		case s.DropDuplicateFK != "":
			if !tableExists {
				res.Skipped = append(res.Skipped, s.DropDuplicateFK)
				continue
			}
			var twin bool
			err := conn.QueryRow(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM pg_constraint a
					JOIN pg_constraint b ON b.conrelid = a.conrelid AND b.oid <> a.oid AND b.contype = 'f'
						AND pg_get_constraintdef(b.oid) = pg_get_constraintdef(a.oid)
					WHERE a.contype = 'f' AND a.conname = $1 AND a.conrelid = to_regclass($2))`,
				s.DropDuplicateFK, "public."+s.Table).Scan(&twin)
			if err != nil {
				res.Failed[s.DropDuplicateFK] = err
				continue
			}
			if !twin {
				res.Skipped = append(res.Skipped, s.DropDuplicateFK)
				continue
			}
			if exec(s.DropDuplicateFK, fmt.Sprintf("ALTER TABLE public.%s DROP CONSTRAINT IF EXISTS %s", s.Table, s.DropDuplicateFK)) {
				res.Dropped = append(res.Dropped, s.DropDuplicateFK)
			}
		}
	}
	return res, true, nil
}

func indexState(ctx context.Context, conn *pgxpool.Conn, name string) (valid, exists bool, err error) {
	err = conn.QueryRow(ctx, `SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = $1`, name).Scan(&valid)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, nil
		}
		return false, false, err
	}
	return valid, true, nil
}

// Start runs Ensure in the background (index builds must never hold up the
// service coming up) and logs the outcome.
func Start(ctx context.Context, pool *pgxpool.Pool, plan []Step) {
	go func() {
		started := time.Now()
		res, locked, err := Ensure(ctx, pool, plan)
		switch {
		case err != nil:
			log.Printf("dbindex: %v", err)
		case !locked:
			log.Printf("dbindex: another instance is applying the plan")
		default:
			log.Printf("dbindex: done in %s — created %v, rebuilt %v, dropped %v, already fine %d",
				time.Since(started).Round(time.Millisecond), res.Created, res.Rebuilt, res.Dropped, len(res.Skipped))
			for name, err := range res.Failed {
				log.Printf("dbindex: %s failed (tried again at the next start): %v", name, err)
			}
		}
	}()
}
