-- 019: allow the 'unknown' delivery outcome.
--
-- The sender and reconciler already write/read MsgUnknown for a request that
-- failed without saying whether it was accepted, but the original check
-- constraint never allowed it. Every such write failed, so an unknown outcome
-- disappeared from the ledger instead of being surfaced for a human decision.
--
-- Idempotent: drop and recreate the named constraint.
ALTER TABLE campaign_messages DROP CONSTRAINT IF EXISTS campaign_messages_status_check;
ALTER TABLE campaign_messages ADD CONSTRAINT campaign_messages_status_check
  CHECK (status IN ('queued', 'sending', 'sent', 'delivered', 'failed', 'unknown', 'blocked'));
