-- 007: indexes for catalogue search at hundreds-of-organisations scale.
--
-- Everything here exists because the bot has no search path at all today:
-- every list handler loads its full result set and scans it in Go, which is
-- why /orgs becomes unreachable past org #100 and handleStats loads every
-- medicine in the system just to count them.
--
-- Idempotent: CREATE INDEX IF NOT EXISTS throughout.

-- Trigram matching powers the "find" commands. ILIKE '%term%' cannot use a
-- btree index; without pg_trgm every search is a sequential scan across tens
-- of thousands of products.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Organisation lookup by name.
CREATE INDEX IF NOT EXISTS idx_companies_name_trgm
  ON companies USING gin (name gin_trgm_ops);

-- Product search by the three names an operator might recall: the brand on
-- the box, the molecule, and the catalogue entry.
CREATE INDEX IF NOT EXISTS idx_medicines_name_trgm
  ON medicines USING gin (name gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_medicines_brand_trgm
  ON medicines USING gin (brand gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_medicines_generic_trgm
  ON medicines USING gin (generic_name gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_medicines_manufacturer_trgm
  ON medicines USING gin (manufacturer gin_trgm_ops);

-- Catalogue filters (in stock, by form, expiring before a date) always run
-- scoped to one organisation.
CREATE INDEX IF NOT EXISTS idx_medicines_company_stock
  ON medicines (company_id, stock_qty);

CREATE INDEX IF NOT EXISTS idx_medicines_company_expiry
  ON medicines (company_id, expiry_date)
  WHERE expiry_date IS NOT NULL;

-- "Which organisations stock Paracetamol 500mg?" across every organisation.
CREATE INDEX IF NOT EXISTS idx_medicines_generic_company
  ON medicines (normalised_name, company_id);

-- ---------------------------------------------------------------------------
-- Campaign dispatch.
--
-- ClaimQueuedRecipients orders by created_at filtered on status = 'queued',
-- but 002's partial index is (created_at) WHERE status = 'queued' -- it does
-- not carry campaign_id, so the query sorts every queued row in the system on
-- each poll. This one matches the query.
-- ---------------------------------------------------------------------------
CREATE INDEX IF NOT EXISTS idx_campaign_messages_claim
  ON campaign_messages (campaign_id, status, created_at);

-- ReconcileCampaignDelivery joins on provider_message_id.
CREATE INDEX IF NOT EXISTS idx_campaign_messages_provider
  ON campaign_messages (provider_message_id)
  WHERE provider_message_id IS NOT NULL;
