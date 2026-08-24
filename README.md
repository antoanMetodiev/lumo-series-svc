# lumo-series-svc

Series/episodes catalog microservice for AuroraFlix — rewritten from
Java/Spring Boot to Go, endpoint-for-endpoint and behavior-for-behavior
compatible (including a couple of the original's own quirks — see comments
in internal/series), to compare real-world RAM usage on Render's free tier
against the same rewrite already done for lumo-movies-svc.

## Run locally

```bash
go run ./cmd/server
```

Needs the same environment variables the Java service used: `DATABASE_URL`,
`DATABASE_USERNAME`, `DATABASE_PASSWORD`, `TMDB_API_KEY`, `TMDB_BASE_URL`,
`INTERNAL_SERVICE_SECRET`, and optionally `GRAFANA_OTLP_ENABLED` /
`GRAFANA_OTLP_ENDPOINT` / `GRAFANA_OTLP_AUTH`.

## Deploy

`Dockerfile` builds a static binary on a distroless base image — no JDK, no
Gradle. Render picks it up the same way it did the Java Dockerfile.

## Structure

- `cmd/server` — entrypoint, wiring
- `internal/models` — wire types (JSON field names match the old Jackson
  output exactly, including its quirks — see the comments in models.go)
- `internal/series` — the series/episodes catalog, comments, reactions, and
  the TMDB-backed catalog generator (mirrors SeriesController/
  SeriesCommentsController/ActorController + SeriesService)
- `internal/actors`, `internal/tmdb`, `internal/authmw`, `internal/dbx`,
  `internal/metrics`, `internal/reqlog`, `internal/config` — supporting
  pieces, each with a package doc comment pointing at the Java class it
  replaces. `actors` reads/writes the same shared `actors` table
  lumo-movies-svc uses, but resolves an already-known actor by
  (name, image) instead of imdb_id — series-svc's own choice, preserved.
