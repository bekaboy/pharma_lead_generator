-- 014: the company and tier a contact belongs to.
--
-- The contacts template has offered company_name and tier since it was written,
-- the importer has carried them in the staged payload, and the Buyer struct has
-- always had the fields -- but the buyers table never had the columns.
--
-- The result was an import that could never succeed. The staging diff selects
-- these columns to compare an uploaded row against what is already stored, so
-- every contacts upload failed before it could even be previewed, and the
-- ledger shows no contacts batch has ever been applied. The failure surfaced as
-- a bare database error naming a column the operator has no way to connect to
-- the file they just uploaded.
--
-- Empty-string defaults rather than NULL: every other text column on this table
-- is NOT NULL DEFAULT '', the readers COALESCE them, and a distributor who
-- leaves the column blank in the template means "not given", not "unknown".
--
-- Idempotent: ADD COLUMN IF NOT EXISTS / CREATE INDEX IF NOT EXISTS.

ALTER TABLE buyers ADD COLUMN IF NOT EXISTS company_name text NOT NULL DEFAULT '';
ALTER TABLE buyers ADD COLUMN IF NOT EXISTS tier         text NOT NULL DEFAULT '';

-- Contacts are filtered and grouped by tier when a campaign is composed, the
-- same way region already is, so it gets the same index treatment.
CREATE INDEX IF NOT EXISTS idx_buyers_company_tier
  ON buyers (company_id, tier);
