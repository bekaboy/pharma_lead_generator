-- 029 down: remove pause/resume metadata. Messages and recipients are untouched.

BEGIN;

DROP INDEX IF EXISTS ux_bulk_csv_sends_active_file;
DROP INDEX IF EXISTS idx_bulk_csv_sends_supervisor;
DROP INDEX IF EXISTS idx_bulk_csv_send_recipients_message_id;

ALTER TABLE bulk_csv_sends
  DROP COLUMN IF EXISTS pause_reason,
  DROP COLUMN IF EXISTS paused_at,
  DROP COLUMN IF EXISTS last_progress_at,
  DROP COLUMN IF EXISTS paused_notified_at,
  DROP COLUMN IF EXISTS consecutive_failures,
  DROP COLUMN IF EXISTS remaining;

COMMIT;
