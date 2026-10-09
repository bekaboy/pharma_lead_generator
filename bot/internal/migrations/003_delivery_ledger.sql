-- 003: delivery ledger integrity
--
-- The delivery ledger is written by the sender and read by the reconciler, and
-- the sender must be safe to re-run after a crash. That needs two guarantees
-- this migration adds:

-- 1. One ledger row per (campaign, recipient). The sender claims queued rows
--    with INSERT ... ON CONFLICT DO NOTHING; without a matching unique index
--    Postgres raises "there is no unique or exclusion constraint matching the
--    ON CONFLICT specification" and the send aborts.
CREATE UNIQUE INDEX IF NOT EXISTS campaign_messages_campaign_phone_key
    ON campaign_messages (campaign_id, phone_number);

-- 2. A partial index to find recipients ready to send or reconcile. The queue
--    status is 'queued' (matching the existing partial index).
CREATE INDEX IF NOT EXISTS idx_campaign_messages_reconcile
    ON campaign_messages (campaign_id, status)
    WHERE status IN ('queued', 'sent');

-- 3. When the handset actually received the message. The ledger previously had
--    sent_at but no delivery timestamp, so a campaign could never prove a
--    message arrived -- only that it was handed to httpSMS.
ALTER TABLE campaign_messages
    ADD COLUMN IF NOT EXISTS delivered_at timestamptz;