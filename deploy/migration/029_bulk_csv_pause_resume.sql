-- 029: Pause/resume and stall detection for bulk CSV sends.
--
-- Apply manually (the bot only embeds migrations up to 026):
--   psql "$DATABASE_URL" -f deploy/migration/029_bulk_csv_pause_resume.sql
--
-- Every statement is idempotent so a retry after a partial failure is safe.

BEGIN;

ALTER TABLE bulk_csv_sends
  ADD COLUMN IF NOT EXISTS pause_reason         text,
  ADD COLUMN IF NOT EXISTS paused_at            timestamptz,
  ADD COLUMN IF NOT EXISTS last_progress_at     timestamptz,
  ADD COLUMN IF NOT EXISTS paused_notified_at   timestamptz,
  ADD COLUMN IF NOT EXISTS consecutive_failures integer NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS remaining            bigint  NOT NULL DEFAULT 0;

-- Seed progress so an existing send is not considered stalled on the first tick.
UPDATE bulk_csv_sends s
SET last_progress_at = COALESCE(s.completed_at, s.created_at)
WHERE s.last_progress_at IS NULL;

-- Seed the remaining counter from the recipients.
UPDATE bulk_csv_sends s
SET remaining = c.remaining
FROM (
  SELECT send_id,
         COUNT(*) FILTER (
           WHERE status IN ('queued', 'submitting', 'scheduled', 'sending', 'failed', 'expired')
         ) AS remaining
  FROM bulk_csv_send_recipients
  GROUP BY send_id
) c
WHERE c.send_id = s.id;

-- One active send per CSV file. This is the database-level duplicate guard that
-- stops the same file from being queued three times while a send is running.
CREATE UNIQUE INDEX IF NOT EXISTS ux_bulk_csv_sends_active_file
  ON bulk_csv_sends (file_id)
  WHERE status IN ('queued', 'sending', 'paused') AND file_id IS NOT NULL;

-- Supervisor scan: find sends that have gone quiet.
CREATE INDEX IF NOT EXISTS idx_bulk_csv_sends_supervisor
  ON bulk_csv_sends (status, last_progress_at)
  WHERE status IN ('queued', 'sending');

-- The notification claim guards on paused sends; keep that lookup cheap.
CREATE INDEX IF NOT EXISTS idx_bulk_csv_send_recipients_message_id
  ON bulk_csv_send_recipients (message_id)
  WHERE message_id IS NOT NULL;

COMMIT;
