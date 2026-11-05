-- 006: organisation and product profile fields.
--
-- The catalogue columns added here are what make a pharma catalogue usable.
-- "Paracetamol" is ambiguous on its own; a distributor needs to distinguish
-- 500mg tablets from 125mg/5ml syrup, and to know the generic, the form, the
-- manufacturer and whether it is prescription-only.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS throughout.

-- ---------------------------------------------------------------------------
-- Organisation profile.
--
-- location/address describe the importer's own premises. license_number and
-- license_expires_at drive the /licenses report that flags permits expiring
-- within 90 days. logo_media_id and license_media_id point at rows in media
-- (005); they are plain uuid rather than foreign keys because media is
-- polymorphic and a hard FK would couple the two tables' delete order.
-- ---------------------------------------------------------------------------
ALTER TABLE companies ADD COLUMN IF NOT EXISTS location        text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS address         text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS phone           text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS email           text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS website         text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS description     text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS license_number  text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS license_type    text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS license_issued_at   date;
ALTER TABLE companies ADD COLUMN IF NOT EXISTS license_expires_at  date;
ALTER TABLE companies ADD COLUMN IF NOT EXISTS logo_media_id    uuid;
ALTER TABLE companies ADD COLUMN IF NOT EXISTS license_media_id uuid;

-- Denormalised so /orgs can show a completeness indicator across hundreds of
-- rows without a correlated subquery per row. Maintained by the bot on upload.
ALTER TABLE companies ADD COLUMN IF NOT EXISTS profile_complete boolean NOT NULL DEFAULT false;

-- ---------------------------------------------------------------------------
-- Product profile.
-- ---------------------------------------------------------------------------
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS brand        text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS generic_name text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS strength     text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS dosage_form  text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS manufacturer text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS pack_size    text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS rx_required  boolean NOT NULL DEFAULT false;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS image_media_id uuid;

-- dosage_form is filtered on by the catalogue chips (tablets/syrup/...) and
-- constrained so the filter values cannot drift into free text.
ALTER TABLE medicines DROP CONSTRAINT IF EXISTS medicines_dosage_form_check;
ALTER TABLE medicines ADD CONSTRAINT medicines_dosage_form_check
  CHECK (dosage_form IN ('', 'tablet', 'capsule', 'syrup', 'suspension', 'injection', 'ointment', 'cream', 'drops', 'inhaler', 'other'));

-- ---------------------------------------------------------------------------
-- Import identity.
--
-- A re-uploaded catalogue must update rows rather than duplicate them, so the
-- upsert key is (company, normalised name). normalised_name lowercases and
-- collapses whitespace so "Paracetamol 500mg" and "paracetamol  500mg" are
-- the same product. medicines.name stays the display value.
--
-- This index is deliberately NOT unique.
--
--   1. migrations.Run wraps each file in a transaction, so CREATE UNIQUE INDEX
--      CONCURRENTLY is unavailable, and a plain unique index would fail on any
--      database that already has two same-named products in one organisation
--      -- rolling back the entire migration, profile columns included.
--   2. A partial unique index (WHERE normalised_name <> '') exists but cannot
--      be inferred by a bare ON CONFLICT (company_id, normalised_name); the
--      caller would have to repeat the predicate, which is easy to get wrong.
--
-- So uniqueness is enforced by the importer instead: it SELECTs the existing
-- row for (company_id, normalised_name) and updates it, falling back to INSERT
-- only when none is found. The index here makes that lookup fast.
-- ---------------------------------------------------------------------------
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS normalised_name text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_medicines_company_normalised
  ON medicines (company_id, normalised_name);

-- Rows created before this migration have no normalised_name, so backfill it
-- once rather than leaving them invisible to the upsert key. Normalising the
-- same way the importer does keeps the two in agreement.
UPDATE medicines
   SET normalised_name = lower(regexp_replace(btrim(name), '\s+', ' ', 'g'))
 WHERE normalised_name = '' AND btrim(name) <> '';

-- ---------------------------------------------------------------------------
-- Per-organisation templates.
--
-- templates was global, so every organisation shared one org's wording. A
-- NULL company_id means "shared/global"; organisation templates are listed as
-- global plus own. ListAllTemplates still selects without company_id and
-- keeps working.
-- ---------------------------------------------------------------------------
ALTER TABLE templates ADD COLUMN IF NOT EXISTS company_id uuid REFERENCES companies(id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_templates_company ON templates (company_id, name);

-- ---------------------------------------------------------------------------
-- Inbound updates on a stock or price change, used by the /stock and
-- expiry-clearance views.
-- ---------------------------------------------------------------------------
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS stock_updated_at timestamptz;

UPDATE medicines SET stock_updated_at = updated_at WHERE stock_updated_at IS NULL;
