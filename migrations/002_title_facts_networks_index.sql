-- The /series network filter (DiscoverSeries / DiscoverSeriesCount):
--   EXISTS (SELECT 1 FROM title_facts f
--           WHERE f.kind = 'tv' AND f.tmdb_id = s.tmdb_id AND f.networks ? $n)
-- The join already uses title_facts_pkey (kind, tmdb_id) and
-- idx_series_tmdb_id; this GIN index serves the jsonb `?` match itself, so
-- the filter stays an index lookup as title_facts grows.
CREATE INDEX IF NOT EXISTS idx_title_facts_networks
    ON title_facts USING gin (networks);
