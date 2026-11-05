-- 024: Channel/group registry and richer post ledger.
--
-- The bot can now be added to channels, groups and supergroups, so the registry
-- needs to remember what kind of chat it is and who added it. The post ledger
-- gains a batch id (one multi-target post shares a batch) and a thread id for
-- forum topics. Existing rows are channels, which is the only supported target
-- before this migration.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS / CREATE INDEX IF NOT EXISTS throughout.

ALTER TABLE telegram_channels
  ADD COLUMN IF NOT EXISTS chat_type text NOT NULL DEFAULT 'channel',
  ADD COLUMN IF NOT EXISTS username text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS added_by bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS message_thread_id bigint NOT NULL DEFAULT 0;

ALTER TABLE channel_posts
  ADD COLUMN IF NOT EXISTS batch_id uuid,
  ADD COLUMN IF NOT EXISTS message_thread_id bigint NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_telegram_channels_active
  ON telegram_channels (company_id, active, chat_type, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_channel_posts_batch
  ON channel_posts (batch_id);
