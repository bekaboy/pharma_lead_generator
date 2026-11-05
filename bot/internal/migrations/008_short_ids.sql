-- 008: short IDs for Telegram inline keyboards.
--
-- Every list and detail screen in the bot is an inline keyboard button, and
-- Telegram caps callback_data at 64 bytes. A full uuid is 36 characters, so
-- "p:<uuid>" plus any other key would sit uncomfortably close to the limit and
-- leaves no room for multi-field callbacks.
--
-- short_id is a generated column: the first 12 hex characters of the uuid.
-- Generating it in the database rather than in Go means no insert path has to
-- remember to populate it, so a new code path can never produce a row that the
-- bot is then unable to address from a button.
--
-- On length: 12 hex gives 2^48 values. Birthday probability of a collision in a
-- 30,000-product catalogue is ~1.6e-6 (about 0.05 expected collisions), so the
-- unique index should never fire. For comparison, 8 hex would collide roughly
-- 3,000 times in the same catalogue, and 10 hex ~12 times -- both high enough
-- that the index would reject real inserts. At 12 hex the index is a guard
-- rather than a working part of the system.
--
-- If a collision ever does surface, the insert fails loudly on the unique index
-- and can simply be retried with a fresh uuid; nothing is silently overwritten.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS plus CREATE INDEX IF NOT EXISTS. A
-- generated column is computed for existing rows by the ALTER itself, so no
-- backfill is needed.

ALTER TABLE companies ADD COLUMN IF NOT EXISTS short_id text
  GENERATED ALWAYS AS (left(replace(id::text, '-', ''), 12)) STORED;

CREATE UNIQUE INDEX IF NOT EXISTS idx_companies_short_id ON companies (short_id);

ALTER TABLE medicines ADD COLUMN IF NOT EXISTS short_id text
  GENERATED ALWAYS AS (left(replace(id::text, '-', ''), 12)) STORED;

CREATE UNIQUE INDEX IF NOT EXISTS idx_medicines_short_id ON medicines (short_id);

-- The catalogue chips ("which Paracetamol do we stock?") filter by short id
-- from a callback, so this lookup is on the hot path.
CREATE INDEX IF NOT EXISTS idx_medicines_short_company
  ON medicines (short_id, company_id);
