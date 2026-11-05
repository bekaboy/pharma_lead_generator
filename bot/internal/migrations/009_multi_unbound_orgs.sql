-- 009: allow more than one unbound organisation.
--
-- 002 creates:
--
--   CREATE UNIQUE INDEX idx_companies_chat_active
--     ON companies (telegram_chat_id) WHERE telegram_chat_id IS NOT NULL AND deleted_at IS NULL;
--
-- CreateCompany however inserts telegram_chat_id = 0 as the "not bound yet"
-- sentinel (orgs.go), because a chat id is only known once the owner registers.
-- The index therefore treats every unbound organisation as the same value, and
-- the second INSERT fails with:
--
--   ERROR: duplicate key value violates unique constraint "idx_companies_chat_active"
--   DETAIL: Key (telegram_chat_id)=(0) already exists.
--
-- In practice this caps the deployment at one unbound organisation, which
-- contradicts the whole model -- an administrator creates many organisations up
-- front and each owner binds their own chat later.
--
-- The invariant the index is actually there to protect is "one organisation per
-- Telegram chat", so it should only constrain rows that are bound. Excluding the
-- 0 sentinel keeps that guarantee: BindCompanyChat sets a real chat id, and a
-- second organisation attempting to bind a chat that is already taken now still
-- fails, on this index.
--
-- The index is dropped and recreated rather than altered because CREATE INDEX
-- CONCURRENTLY is unavailable: migrations.Run wraps each file in a transaction.
-- DROP INDEX takes a brief ACCESS EXCLUSIVE lock, which is acceptable during a
-- boot-time migration on a table this small.

DROP INDEX IF EXISTS idx_companies_chat_active;

CREATE UNIQUE INDEX idx_companies_chat_active
  ON companies (telegram_chat_id)
  WHERE telegram_chat_id <> 0 AND deleted_at IS NULL;
