-- GIN index for CareerSpark's Postgres full-text search (see
-- internal/search/search/fts.go): the same expression the search query
-- matches against, so keyword search is index-served at 50k-100k postings
-- instead of a sequential scan with a per-row to_tsvector.
CREATE INDEX jobs_fts_idx ON jobs USING gin (to_tsvector('english', title || ' ' || company || ' ' || coalesce(description, '')));
