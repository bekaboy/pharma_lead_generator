-- 026: workspaces. One Telegram admin owns one workspace; every organisation,
-- staff member, audit row and import batch belongs to exactly one workspace.
--
-- Why: two admins now share one bot/API/dashboard. Isolation cannot be done by
-- deployment any more, so it is a data property. Every list, search, count and
-- create must carry workspace_id, and the database enforces the same rule with
-- NOT NULL + foreign keys so a missing filter fails loudly instead of leaking.
--
-- Admin A keeps every existing row: the backfills below are what make the
-- migration safe to apply to the live database. Admin B starts empty.
--
-- Idempotent: safe to run on every boot (the bot applies all migrations).

CREATE TABLE IF NOT EXISTS workspaces (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name              text NOT NULL,
  owner_telegram_id bigint NOT NULL UNIQUE,
  -- The httpSMS account this workspace logs into in the mini app. Phones and
  -- messages are scoped by this id, so it must never be shared between tenants.
  httpsms_user_id   text NOT NULL UNIQUE,
  -- The number every outbound SMS from this workspace must use.
  sender_number     text NOT NULL,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now()
);

-- Admin A: the existing account and sender.
INSERT INTO workspaces (name, owner_telegram_id, httpsms_user_id, sender_number)
VALUES ('Adulis', 933955823, 'system-user-id', '+251938047515')
ON CONFLICT (owner_telegram_id) DO NOTHING;

-- Admin B: a new httpSMS account; the sender phone is re-registered under it
-- during cutover (see the deployment plan).
INSERT INTO workspaces (name, owner_telegram_id, httpsms_user_id, sender_number)
VALUES ('Admin B', 795434849, 'tg-795434849', '+251991847904')
ON CONFLICT (owner_telegram_id) DO NOTHING;

-- ---------------------------------------------------------------- companies
ALTER TABLE companies ADD COLUMN IF NOT EXISTS workspace_id uuid;

UPDATE companies
   SET workspace_id = (SELECT id FROM workspaces WHERE owner_telegram_id = 933955823)
 WHERE workspace_id IS NULL;

DO $$
BEGIN
  ALTER TABLE companies ALTER COLUMN workspace_id SET NOT NULL;
EXCEPTION WHEN others THEN
  -- Only ignore "already NOT NULL"; anything else (for example a row that the
  -- backfill could not attribute) must stop the migration.
  IF SQLERRM NOT LIKE '%column "workspace_id" of relation "companies" is already NOT NULL%' THEN
    RAISE;
  END IF;
END $$;

DO $$
BEGIN
  ALTER TABLE companies
    ADD CONSTRAINT companies_workspace_fk
    FOREIGN KEY (workspace_id) REFERENCES workspaces(id) ON DELETE RESTRICT;
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

CREATE INDEX IF NOT EXISTS idx_companies_workspace
  ON companies (workspace_id, status, created_at DESC);

-- Duplicate names are only a problem inside one workspace: Acme may exist for
-- both admins and neither should be told the other one's name is taken.
CREATE UNIQUE INDEX IF NOT EXISTS idx_companies_workspace_name
  ON companies (workspace_id, lower(btrim(name)))
  WHERE deleted_at IS NULL;

-- -------------------------------------------------------------------- staff
ALTER TABLE staff ADD COLUMN IF NOT EXISTS workspace_id uuid;

-- Admin B was added through /staff before workspaces existed, so he currently
-- sits in Admin A's table. Move him (and only him) to B; everyone else stays.
UPDATE staff
   SET workspace_id = CASE
         WHEN telegram_id = 795434849
           THEN (SELECT id FROM workspaces WHERE owner_telegram_id = 795434849)
         ELSE (SELECT id FROM workspaces WHERE owner_telegram_id = 933955823)
       END
 WHERE workspace_id IS NULL;

ALTER TABLE staff ALTER COLUMN workspace_id SET NOT NULL;

DO $$
BEGIN
  ALTER TABLE staff
    ADD CONSTRAINT staff_workspace_fk
    FOREIGN KEY (workspace_id) REFERENCES workspaces(id) ON DELETE RESTRICT;
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

CREATE INDEX IF NOT EXISTS idx_staff_workspace
  ON staff (workspace_id) WHERE active = true;

-- ---------------------------------------------------------------- audit_log
ALTER TABLE audit_log ADD COLUMN IF NOT EXISTS workspace_id uuid;

UPDATE audit_log a
   SET workspace_id = COALESCE(
         (SELECT s.workspace_id FROM staff s WHERE s.telegram_id = a.staff_telegram_id),
         (SELECT id FROM workspaces WHERE owner_telegram_id = 933955823)
       )
 WHERE a.workspace_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_audit_workspace
  ON audit_log (workspace_id, created_at DESC);

-- ----------------------------------------------------------- import_batches
ALTER TABLE import_batches ADD COLUMN IF NOT EXISTS workspace_id uuid;

UPDATE import_batches ib
   SET workspace_id = COALESCE(
         (SELECT c.workspace_id FROM companies c WHERE c.id = ib.company_id),
         (SELECT s.workspace_id FROM staff s WHERE s.telegram_id = ib.created_by),
         (SELECT id FROM workspaces WHERE owner_telegram_id = 933955823)
       )
 WHERE ib.workspace_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_import_batches_workspace
  ON import_batches (workspace_id, created_at DESC);
