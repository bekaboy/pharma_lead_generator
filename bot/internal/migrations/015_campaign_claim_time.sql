-- 015: when a recipient was claimed.
--
-- The reclaim that rescues rows a crashed run left in 'sending' keyed on
-- created_at, the time the row was staged, not the time a worker took it. A
-- campaign staged more than ten minutes earlier therefore had its *in-flight*
-- rows reclaimed by any second run: the dispatcher picking up a handler-started
-- campaign, or a manual /broadcast resuming one already running. The first
-- sender never re-reads the status, so it finished sending the batch it held
-- while the second claimed the same rows and sent them again -- two SMS to the
-- same recipient, both billed.
--
-- claimed_at records when a worker actually took the row, which is the only
-- time the stale window can be measured from.
--
-- Additive and idempotent. Existing rows are left NULL: a row stranded before
-- this migration has no claim time, and the reclaim treats NULL as "claimed
-- long ago, when it was staged" so those rows are still recovered rather than
-- stranded forever.

ALTER TABLE campaign_messages ADD COLUMN IF NOT EXISTS claimed_at timestamptz;

-- The reclaim scans by campaign and status. The existing index on
-- (campaign_id, status) already covers it; this partial index keeps the scan
-- small when a campaign has a long sent history.
CREATE INDEX IF NOT EXISTS idx_campaign_messages_sending
  ON campaign_messages (campaign_id, status, claimed_at)
  WHERE status = 'sending';
