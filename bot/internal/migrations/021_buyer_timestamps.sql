-- 021: restore the buyers timestamps promised by 001.
--
-- Some deployments created the buyers table before 001 was tracked, so the
-- CREATE TABLE IF NOT EXISTS did not add created_at/updated_at. Inbound routing
-- orders competing buyer rows by created_at and failed with SQLSTATE 42703 on
-- those databases. Keep this idempotent for databases that already have them.
ALTER TABLE buyers
  ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
