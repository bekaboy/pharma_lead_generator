-- 018: importer self-service and the promotion approval loop.
--
-- Importers are organisations too, but their contact person needs a way in
-- without receiving the admin's invite code. An org invite is a single-use,
-- expiring token bound to one company; it is stored hashed so a database read
-- cannot be replayed as a working link.
--
-- The approval loop is admin -> importer -> admin: the operator builds the
-- catalogue, the importer confirms the products may be promoted, and any later
-- change to identity/claims needs re-approval. Commercial facts (price, stock,
-- packaging) do not, which is what keeps the operator out of the daily loop.
--
-- Idempotent: CREATE TABLE IF NOT EXISTS / ADD COLUMN IF NOT EXISTS throughout.

CREATE TABLE IF NOT EXISTS org_invites (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id  uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  token_hash  text NOT NULL UNIQUE,
  role        text NOT NULL DEFAULT 'importer' CHECK (role IN ('importer')),
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  created_by  bigint NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_org_invites_company
  ON org_invites (company_id, created_at DESC);

-- When the operator asked the importer to confirm a product.
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS promotion_requested_at timestamptz;

-- An upcoming product is useful to the importer and to a teaser campaign; the
-- column is optional and never inferred from expiry.
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS launch_date date;

-- The importer's last confirmation that the product data is current.
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS verified_at timestamptz;

-- Organisation-level "I checked my catalogue this month", used by nudges so a
-- reply of "no changes" needs no edit to every product.
ALTER TABLE companies ADD COLUMN IF NOT EXISTS last_verified_at timestamptz;

-- Pausing is a display/composer filter, never a mutation of approval state:
-- resuming must not silently re-approve a product whose claims changed.
ALTER TABLE companies ADD COLUMN IF NOT EXISTS promotions_paused boolean NOT NULL DEFAULT false;

-- The composer asks for approved products of one importer, newest first.
CREATE INDEX IF NOT EXISTS idx_medicines_promotable
  ON medicines (company_id, promotion_status, updated_at DESC);
