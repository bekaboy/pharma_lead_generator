-- 001: base tables for the Telegram promotion bot.
--
-- This file was missing from the repository even though 002 through 004 all
-- ALTER these tables. migrations.Run embeds *.sql and applies them in filename
-- order, so without this file a fresh database fails at 002's
-- "ALTER TABLE companies" and the bot cannot bootstrap. Live deployments only
-- worked because the tables had been created by hand.
--
-- Idempotent: every statement is CREATE ... IF NOT EXISTS, so applying this to
-- an existing database is a complete no-op. That matters because the bot's
-- tables live in the same Postgres as the httpSMS API (see runner.go), which
-- is NOT created by the API's GORM automigrate.
--
-- Types were inferred from the query shapes in internal/services/*.go. Where a
-- column already exists the IF NOT EXISTS guards mean this file never
-- overwrites it, so an existing deployment's real types always win.

-- ---------------------------------------------------------------------------
-- companies: one pharmaceutical importer / distributor.
--
-- telegram_chat_id is created NOT NULL DEFAULT 0 because every Go scan reads it
-- into an int64, where a NULL fails to decode. 002 relaxes the constraint to
-- allow NULL and builds a partial index over it; the Go selects in orgs.go and
-- supabase.go must therefore wrap this column in COALESCE(..., 0).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS companies (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name             text NOT NULL,
  telegram_chat_id bigint NOT NULL DEFAULT 0,
  api_key          text NOT NULL DEFAULT '',
  invite_code      text NOT NULL DEFAULT '',
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

-- Lookups by invite code happen on every /start and every admin lookup.
CREATE UNIQUE INDEX IF NOT EXISTS idx_companies_invite_code
  ON companies (invite_code) WHERE invite_code <> '';

-- GetCompanyForChat / ListCompanies filter and order on this pair.
CREATE INDEX IF NOT EXISTS idx_companies_chat_lookup
  ON companies (telegram_chat_id) WHERE telegram_chat_id <> 0;

-- ---------------------------------------------------------------------------
-- buyers: the business contacts an organisation markets to.
--
-- The unique constraint is not optional: BulkInsertBuyers upserts with
-- ON CONFLICT (company_id, phone_number), and Postgres raises
-- "there is no unique or exclusion constraint matching the ON CONFLICT
-- specification" without it.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS buyers (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id   uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  phone_number text NOT NULL,
  name         text NOT NULL DEFAULT '',
  region       text NOT NULL DEFAULT '',
  tags         text[] NOT NULL DEFAULT '{}',
  opt_in       boolean NOT NULL DEFAULT true,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_buyers_company_phone
  ON buyers (company_id, phone_number);

-- ListBuyers filters on company_id + region and on $tag = ANY(tags).
CREATE INDEX IF NOT EXISTS idx_buyers_company_region
  ON buyers (company_id, region);

-- ---------------------------------------------------------------------------
-- medicines: an organisation's product catalogue.
--
-- 002 adds the review columns (promotion_status, submitted_at, reviewed_at,
-- reviewed_by, rejection_reason). price is numeric because the selects wrap it
-- in COALESCE(m.price, 0) and scan into a float64.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS medicines (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  name       text NOT NULL,
  category   text NOT NULL DEFAULT '',
  unit       text NOT NULL DEFAULT '',
  price      numeric NOT NULL DEFAULT 0,
  stock_qty  integer NOT NULL DEFAULT 0,
  expiry_date date,
  notes      text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_medicines_company
  ON medicines (company_id, name);

-- ---------------------------------------------------------------------------
-- templates: the wording used to render an SMS.
--
-- 006 adds company_id so each organisation gets its own wording; until then
-- this stays global, which is why ListAllTemplates selects no org column.
-- Defined before campaigns because campaigns.template_id references it.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS templates (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL,
  content    text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- UpsertTemplate relies on ON CONFLICT (name).
CREATE UNIQUE INDEX IF NOT EXISTS idx_templates_name ON templates (name);

-- ---------------------------------------------------------------------------
-- campaigns: one send of one template to one organisation's contacts.
--
-- medicine_ids is text[] because Go scans it into []string
-- (Campaign.MedicineIDs).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS campaigns (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id      uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  template_id     uuid REFERENCES templates(id) ON DELETE SET NULL,
  medicine_ids    text[] NOT NULL DEFAULT '{}',
  recipient_count integer NOT NULL DEFAULT 0,
  status          text NOT NULL DEFAULT 'queued',
  sent_at         timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_campaigns_company
  ON campaigns (company_id, created_at DESC);

-- The background dispatcher in phase 7 polls on (status, created_at).
CREATE INDEX IF NOT EXISTS idx_campaigns_status_created
  ON campaigns (status, created_at);
