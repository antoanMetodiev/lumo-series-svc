-- Run this against lumo-series-svc's own Aiven Postgres BEFORE deploying the
-- trending endpoints — GET /get-trending-series will 500 until the table exists.
--
-- Mirrors movies-svc's trending_movies column for column, minus its `version`
-- column (series-svc's entities never had @Version) and with movie_id renamed
-- to series_id, which holds the TMDB tv id.
--
-- There is no migration tooling in this repo; schema is managed by hand, same
-- as the episodes.vidm_player / players_checked columns were.

CREATE TABLE IF NOT EXISTS trending_series (
    id                 uuid PRIMARY KEY,
    title              text        NOT NULL,
    poster_img_url     text        NOT NULL,
    special_text       text,
    trailer_url        text,
    search_tag         text        NOT NULL,
    genres             text        NOT NULL,
    description        text,
    release_date       text,
    tmdb_rating        text,
    background_img_url text,
    created_at         timestamptz NOT NULL,
    series_id          text        NOT NULL,
    trailer_video_url  text        NOT NULL,
    logo_url           text
);

-- saveTrendingSeries looks a row up by series_id on every generate run, and
-- the id is one-row-per-title by definition.
CREATE UNIQUE INDEX IF NOT EXISTS trending_series_series_id_idx
    ON trending_series (series_id);

-- Get10TrendingSeries orders by created_at DESC.
CREATE INDEX IF NOT EXISTS trending_series_created_at_idx
    ON trending_series (created_at DESC);
