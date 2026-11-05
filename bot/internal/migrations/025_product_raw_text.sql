ALTER TABLE medicines
  ADD COLUMN IF NOT EXISTS raw_text text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_medicines_raw_text_trgm
  ON medicines USING gin (raw_text gin_trgm_ops);
