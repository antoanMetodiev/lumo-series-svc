// Command server is the Go rewrite of lumo-series-svc (originally Spring
// Boot). Endpoint paths, params, status codes, and stored data all mirror
// the Java service exactly — see internal/series for the per-file notes on
// where behavior was intentionally preserved (including a couple of the
// original's own quirks, like the genre-string trailing period and the
// off-by-one cast-list cap) vs. where a Java-only implementation detail
// (Hibernate cascades) was replaced with a plain, equivalent SQL statement.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lumo-series-svc/internal/actors"
	"lumo-series-svc/internal/authmw"
	"lumo-series-svc/internal/blocklist"
	"lumo-series-svc/internal/cachepurge"
	"lumo-series-svc/internal/config"
	"lumo-series-svc/internal/dbindex"
	"lumo-series-svc/internal/dbx"
	"lumo-series-svc/internal/errtrack"
	"lumo-series-svc/internal/i18n"
	"lumo-series-svc/internal/indexnow"
	"lumo-series-svc/internal/metrics"
	"lumo-series-svc/internal/ratings"
	"lumo-series-svc/internal/reqlog"
	"lumo-series-svc/internal/semantic"
	"lumo-series-svc/internal/series"
	"lumo-series-svc/internal/tmdb"
	"lumo-series-svc/internal/trending"
)

// protectedPaths mirrors SecurityConfig.PROTECTED_PATHS exactly.
var protectedPaths = []string{
	"/post-series-comment", "/update-series-comment", "/delete-series-comment", "/react-series-comment",
	// The admin's DMCA takedowns (internal/series/takedown.go) — called by the site's server with the secret.
	"/admin",
}

func main() {
	cfg := config.Load()
	defer errtrack.Init("lumo-series-svc")()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := dbx.Dial(ctx, cfg.DatabaseURL, cfg.DBUsername, cfg.DBPassword)
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	dbx.StartKeepAlivePing(ctx, pool, log.Printf)

	if err := blocklist.EnsureTable(ctx, pool); err != nil {
		log.Printf("blocked_titles: could not create the table: %v", err)
	}

	// Catalog changes -> purge the site's edge cache (internal/cachepurge).
	cachepurge.Start(ctx, pool, os.Getenv("CACHE_PURGE_URL"), cfg.InternalSecret, os.Getenv("CACHE_PURGE_DISABLED") == "true")

	// New titles -> IndexNow (Bing, Yandex, …) within ~10 min; Oracle only.
	indexnow.Start(ctx, pool, indexnow.Series)

	// The indexes the catalog queries need (internal/dbindex), in the background.
	dbindex.Start(ctx, pool, dbindex.Series)
	// Actors without a profile picture: removed at start (internal/actors/purge.go).
	actors.StartPurge(ctx, pool)

	shutdownMetrics, err := metrics.Start(ctx, cfg.GrafanaEnabled, cfg.GrafanaEndpoint, cfg.GrafanaAuth)
	if err != nil {
		log.Printf("metrics exporter did not start: %v", err)
		shutdownMetrics = func(context.Context) error { return nil }
	}
	defer shutdownMetrics(context.Background())

	tmdbClient := tmdb.New(cfg.TMDBBaseURL, cfg.TMDBAPIKey)
	ratings.NewRefresher(pool, tmdbClient).Start(ctx)

	actorsRepo := actors.NewRepository(pool)
	seriesRepo := series.NewRepository(pool)
	generateSvc := series.NewGenerateService(tmdbClient, seriesRepo, actorsRepo)
	// New episodes as they air, without the button (internal/series/newepisodes.go; Oracle only).
	series.NewNewEpisodes(seriesRepo, generateSvc, pool).Start(ctx)
	// Search by description (internal/semantic; EMBED_URL = the embed container, Oracle only).
	semanticSvc := semantic.New(semantic.Config{TitleTable: "series", Kind: "series"}, pool, os.Getenv("EMBED_URL"))
	semanticSvc.Start(ctx)
	seriesSvc := series.NewService(seriesRepo, generateSvc).WithSemantic(semanticSvc)
	translator := i18n.New(pool, "tv")
	seriesHandlers := series.NewHandlers(seriesSvc, generateSvc).WithTranslator(translator)

	trendingRepo := trending.NewRepository(pool)
	trendingSvc := trending.NewService(tmdbClient, trendingRepo, seriesRepo, generateSvc)
	trendingHandlers := trending.NewHandlers(trendingSvc).WithTranslator(translator)

	mux := http.NewServeMux()
	seriesHandlers.Register(mux)
	series.NewTakedown(pool).Register(mux)
	trendingHandlers.Register(mux)
	mux.HandleFunc("GET /heartbeat", func(w http.ResponseWriter, r *http.Request) {
		log.Println("==>>>>>>>>>>>>  Heartbeat request received...!")
	})
	// db-keepalive is separate from StartKeepAlivePing's twice-daily
	// in-process ticker: that ticker only fires while this instance is
	// already running, so it can't stop the DB from idling out while Render
	// itself has the service asleep. This is a public, unauthenticated route
	// (outside protectedPaths) meant to be hit by an external
	// cron/lumo-api-gateway's heartbeat.StartFleetDBKeepAlive so the request
	// itself both wakes the instance and touches the DB. Same shape as
	// lumo-payments-svc/lumo-user-svc's own /db-keepalive.
	mux.HandleFunc("GET /db-keepalive", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		var one int
		if err := pool.QueryRow(pingCtx, "SELECT 1").Scan(&one); err != nil {
			log.Printf("db-keepalive: query failed: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	// management.endpoints.web.exposure.include=health — Render's own health
	// check and any uptime monitor hit this.
	mux.HandleFunc("GET /actuator/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"UP"}`))
	})
	// Plain, non-legacy-named alias of the endpoint above -- this is what
	// lumo-api-gateway's heartbeat.StartFleetHealthPing pings on its own
	// 2-minute schedule to keep every downstream service warm on Render's
	// free tier, independent of an end user ever hitting this service.
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"UP"}`))
	})

	handler := reqlog.Middleware(authmw.Gateway(cfg.InternalSecret, protectedPaths)(mux))

	server := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      errtrack.Middleware(handler),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		log.Printf("lumo-series-svc (Go) listening on :%s", cfg.Port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("graceful shutdown failed: %v", err)
	}
}
