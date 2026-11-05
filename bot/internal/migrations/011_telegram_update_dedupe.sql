-- 011: Telegram update dedupe.
--
-- The bot runs a Telegram webhook, and Telegram retries any update it does not
-- receive a 2xx for within about 60 seconds. /broadcast used to dispatch a
-- campaign synchronously inside the webhook handler, so a 5,000-recipient send
-- held the request open for roughly 42 minutes. Telegram timed it out and
-- redelivered the same update, and with nothing recording which updates had
-- been seen, the retry started a second identical campaign to the same
-- recipients.
--
-- Every update id is claimed here before any handler runs. A duplicate is
-- answered immediately and does nothing.
--
-- Rows are pruned rather than kept forever: update ids increase monotonically,
-- so anything older than the retention window can no longer arrive.
--
-- Idempotent: CREATE TABLE/INDEX IF NOT EXISTS.

CREATE TABLE IF NOT EXISTS telegram_updates (
  update_id  bigint PRIMARY KEY,
  kind       text NOT NULL DEFAULT '',
  applied    boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- Pruning scans on age.
CREATE INDEX IF NOT EXISTS idx_telegram_updates_created
  ON telegram_updates (created_at);
