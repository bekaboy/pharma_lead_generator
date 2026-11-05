-- 016: organisation type / TIN and equipment, packaging and bulk pricing.
--
-- Organisations are either wholesalers or importers. The old profile asked for
-- a licence number, type, issue date and expiry; the operator now records the
-- TIN and attaches the licence document instead, so org_type and tin_number are
-- what the profile screen and the approval review actually show.
--
-- Products are no longer only medicines. A distributor's catalogue also carries
-- medical equipment, and both kinds are sold in boxes of units. Bulk pricing is
-- recorded beside the unit price so a campaign can quote either.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS throughout, and the CHECK constraints are
-- dropped before being re-added so a retry of a partially applied file is safe.

ALTER TABLE companies ADD COLUMN IF NOT EXISTS org_type   text NOT NULL DEFAULT '';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS tin_number text NOT NULL DEFAULT '';

ALTER TABLE companies DROP CONSTRAINT IF EXISTS companies_org_type_check;
ALTER TABLE companies ADD CONSTRAINT companies_org_type_check
  CHECK (org_type IN ('', 'wholesale', 'import'));

ALTER TABLE medicines ADD COLUMN IF NOT EXISTS product_type     text NOT NULL DEFAULT 'medicine';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS equipment_name   text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS equipment_info   text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS origin_country   text NOT NULL DEFAULT '';
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS units_per_box    integer NOT NULL DEFAULT 0;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS boxes_per_carton integer NOT NULL DEFAULT 0;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS bulk_price       numeric(12,2) NOT NULL DEFAULT 0;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS bulk_min_qty     integer NOT NULL DEFAULT 0;

ALTER TABLE medicines DROP CONSTRAINT IF EXISTS medicines_product_type_check;
ALTER TABLE medicines ADD CONSTRAINT medicines_product_type_check
  CHECK (product_type IN ('medicine', 'equipment'));

-- The catalogue list is ordered alphabetically by organisation and product, and
-- the edit grid resolves one organisation's rows in name order.
CREATE INDEX IF NOT EXISTS idx_medicines_company_name
  ON medicines (company_id, lower(name));

-- The organisation list is alphabetical rather than newest-first, and the
-- search now matches address and TIN as well as name.
CREATE INDEX IF NOT EXISTS idx_companies_name_lower
  ON companies (lower(name));
