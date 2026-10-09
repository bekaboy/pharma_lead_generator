-- 002: organisations, admins, product review and a delivery ledger.
--
-- Idempotent: safe to run more than once. Apply through the Supabase SQL
-- editor, or:
--   docker run --rm -e PGPASSWORD=... postgres:16-alpine \
--     psql -h <pooler host> -p 5432 -U postgres.<ref> -d postgres -f 002_admin_orgs.sql

-- ---------------------------------------------------------------------------
-- Organisations: an org can now exist before its Telegram chat is known, which
-- is what makes admin-side creation possible at all.
-- ---------------------------------------------------------------------------
ALTER TABLE companies ALTER COLUMN telegram_chat_id DROP NOT NULL;

ALTER TABLE companies ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT 'pending';
ALTER TABLE companies ADD COLUMN IF NOT EXISTS approved_at timestamptz;
ALTER TABLE companies ADD COLUMN IF NOT EXISTS approved_by bigint;
ALTER TABLE companies ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE companies ADD COLUMN IF NOT EXISTS notes text;

CREATE INDEX IF NOT EXISTS idx_companies_status ON companies (status) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_companies_chat_active
  ON companies (telegram_chat_id) WHERE telegram_chat_id IS NOT NULL AND deleted_at IS NULL;

-- Any org that already has a bound chat was registered through the old flow and
-- is trusted; everything else starts pending and needs admin approval.
UPDATE companies
   SET status = 'active', approved_at = COALESCE(approved_at, now())
 WHERE telegram_chat_id IS NOT NULL AND status = 'pending';

-- ---------------------------------------------------------------------------
-- Admins. Seeded from the ADMIN_TELEGRAM_IDS env var on first boot; managed at
-- runtime from here on.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS staff (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  telegram_id bigint NOT NULL UNIQUE,
  name        text NOT NULL DEFAULT '',
  role        text NOT NULL DEFAULT 'admin' CHECK (role IN ('admin','operator','viewer')),
  active      boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Products submitted to the promotional organisation for review.
-- ---------------------------------------------------------------------------
ALTER TABLE medicines
  ADD COLUMN IF NOT EXISTS promotion_status text NOT NULL DEFAULT 'draft'
    CHECK (promotion_status IN ('draft','submitted','approved','rejected'));
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS submitted_at timestamptz;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS reviewed_at timestamptz;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS reviewed_by bigint;
ALTER TABLE medicines ADD COLUMN IF NOT EXISTS rejection_reason text;

CREATE INDEX IF NOT EXISTS idx_medicines_promotion
  ON medicines (promotion_status) WHERE promotion_status = 'submitted';

-- ---------------------------------------------------------------------------
-- Delivery ledger. campaign_messages is both the durable send queue and the
-- per-recipient record of what actually happened; the partial index keeps the
-- worker's "what is still queued" scan cheap.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS campaign_messages (
  id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  campaign_id         uuid NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
  buyer_id            uuid REFERENCES buyers(id) ON DELETE SET NULL,
  phone_number        text NOT NULL,
  status              text NOT NULL DEFAULT 'queued'
                        CHECK (status IN ('queued','sending','sent','delivered','failed','blocked')),
  attempts            int NOT NULL DEFAULT 0,
  provider_message_id text,
  error               text,
  created_at          timestamptz NOT NULL DEFAULT now(),
  sent_at             timestamptz
);

CREATE INDEX IF NOT EXISTS idx_campaign_messages_campaign ON campaign_messages (campaign_id);
CREATE INDEX IF NOT EXISTS idx_campaign_messages_queue
  ON campaign_messages (created_at) WHERE status = 'queued';

-- ---------------------------------------------------------------------------
-- Audit trail for administrative actions on customer data.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS audit_log (
  id                bigserial PRIMARY KEY,
  staff_telegram_id bigint,
  action            text NOT NULL,
  target_table      text,
  target_id         text,
  details           jsonb,
  created_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_audit_log_created ON audit_log (created_at DESC);