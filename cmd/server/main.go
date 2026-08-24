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
	"lumo-series-svc/internal/config"
	"lumo-series-svc/internal/dbx"
	"lumo-series-svc/internal/metrics"
	"lumo-series-svc/internal/reqlog"
	"lumo-series-svc/internal/series"
	"lumo-series-svc/internal/tmdb"
)

// protectedPaths mirrors SecurityConfig.PROTECTED_PATHS exactly.
var protectedPaths = []string{
	"/post-series-comment", "/update-series-comment", "/delete-series-comment", "/react-series-comment",
}

func main() {
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := dbx.Dial(ctx, cfg.DatabaseURL, cfg.DBUsername, cfg.DBPassword)
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	dbx.StartKeepAlivePing(ctx, pool, log.Printf)

	shutdownMetrics, err := metrics.Start(ctx, cfg.GrafanaEnabled, cfg.GrafanaEndpoint, cfg.GrafanaAuth)
	if err != nil {
		log.Printf("metrics exporter did not start: %v", err)
		shutdownMetrics = func(context.Context) error { return nil }
	}
	defer shutdownMetrics(context.Background())

	tmdbClient := tmdb.New(cfg.TMDBBaseURL, cfg.TMDBAPIKey)

	actorsRepo := actors.NewRepository(pool)
	seriesRepo := series.NewRepository(pool)
	generateSvc := series.NewGenerateService(tmdbClient, seriesRepo, actorsRepo)
	seriesSvc := series.NewService(seriesRepo, generateSvc)
	seriesHandlers := series.NewHandlers(seriesSvc, generateSvc)

	mux := http.NewServeMux()
	seriesHandlers.Register(mux)
	mux.HandleFunc("GET /heartbeat", func(w http.ResponseWriter, r *http.Request) {
		log.Println("==>>>>>>>>>>>>  Heartbeat request received...!")
	})
	// management.endpoints.web.exposure.include=health — Render's own health
	// check and any uptime monitor hit this.
	mux.HandleFunc("GET /actuator/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"UP"}`))
	})

	handler := reqlog.Middleware(authmw.Gateway(cfg.InternalSecret, protectedPaths)(mux))

	server := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      handler,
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
