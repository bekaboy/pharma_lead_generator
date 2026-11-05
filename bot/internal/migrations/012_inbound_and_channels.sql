-- 012: inbound replies, customer timeline, and the Telegram channel.
--
-- Until now the bot could only send. It had no way to hear a reply, so a
-- contact who answered "what is the price?" generated no record, and a contact
-- who wanted to stop generated none either. Contacts are business customers who
-- agreed to be messaged, but consent is per contact: one who replies STOP has
-- withdrawn, and there has to be a path that honours that.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS / CREATE TABLE IF NOT EXISTS throughout.

-- ---------------------------------------------------------------------------
-- Customer timeline.
--
-- An append-only record of everything that happened to a contact: a message
-- sent, a reply received, consent withdrawn. This is what makes a customer
-- record a record rather than a phone number, and it is what a /customer view
-- reads. It is deliberately append-only -- correcting history is done by
-- recording a later event, never by editing an earlier one.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_events (
  id          bigserial PRIMARY KEY,
  company_id  uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  buyer_id    uuid REFERENCES buyers(id) ON DELETE SET NULL,
  phone       text NOT NULL DEFAULT '',

  -- message_sent, message_delivered, message_failed, reply_received,
  -- consent_withdrawn, interest, note, campaign_queued
  event_type  text NOT NULL,

  -- The message or reply text. Kept because a reply is the whole point; an
  -- operator asking "what did they say?" is the common case.
  body        text NOT NULL DEFAULT '',

  -- Links the event back to the ledger row, so a reply can be traced to the
  -- exact campaign that prompted it.
  campaign_id uuid REFERENCES campaigns(id) ON DELETE SET NULL,

  -- The httpSMS message id, for reconciling against the API's own log.
  provider_message_id text NOT NULL DEFAULT '',

  metadata   jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- A contact's timeline, newest first.
CREATE INDEX IF NOT EXISTS idx_customer_events_buyer
  ON customer_events (buyer_id, created_at DESC);

-- Per-organisation activity feed and reply-rate reporting.
CREATE INDEX IF NOT EXISTS idx_customer_events_company
  ON customer_events (company_id, created_at DESC);

-- Response-rate queries filter on one type over a window.
CREATE INDEX IF NOT EXISTS idx_customer_events_type
  ON customer_events (event_type, created_at DESC);

-- ---------------------------------------------------------------------------
-- Reply handling.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS inbound_messages (
  id            bigserial PRIMARY KEY,
  -- The httpSMS message id, which is what makes a redelivered webhook a no-op.
  message_id    text NOT NULL UNIQUE,
  company_id    uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  buyer_id      uuid REFERENCES buyers(id) ON DELETE SET NULL,
  contact       text NOT NULL,
  content       text NOT NULL DEFAULT '',
  received_at   timestamptz NOT NULL DEFAULT now(),
  -- The matched keyword, or "" when the reply did not match any.
  matched       text NOT NULL DEFAULT '',
  handled       boolean NOT NULL DEFAULT false,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_inbound_messages_handled
  ON inbound_messages (handled, received_at DESC);

-- ---------------------------------------------------------------------------
-- Telegram as a second channel.
--
-- Telegram is free and carries images, which SMS cannot. A product photo is
-- therefore only useful once a contact can be reached on Telegram, which is
-- why this is a channel rather than a nice-to-have.
--
-- telegram_chat_id is separate from the SMS number and opt-in is separate from
-- the SMS opt_in: a contact may consent to SMS but not to being messaged on
-- Telegram, and conflating the two would be a consent failure in one direction
-- or the other.
-- ---------------------------------------------------------------------------
ALTER TABLE buyers ADD COLUMN IF NOT EXISTS telegram_chat_id bigint;
ALTER TABLE buyers ADD COLUMN IF NOT EXISTS telegram_opt_in boolean NOT NULL DEFAULT false;
ALTER TABLE buyers ADD COLUMN IF NOT EXISTS telegram_username text NOT NULL DEFAULT '';
ALTER TABLE buyers ADD COLUMN IF NOT EXISTS last_contacted_at timestamptz;

CREATE INDEX IF NOT EXISTS idx_buyers_telegram
  ON buyers (company_id, telegram_chat_id) WHERE telegram_chat_id IS NOT NULL;

-- The frequency cap reads this to decide whether a contact has been messaged
-- too often recently.
CREATE INDEX IF NOT EXISTS idx_buyers_last_contacted
  ON buyers (company_id, last_contacted_at DESC);

-- ---------------------------------------------------------------------------
-- Channel selection and scheduling.
-- ---------------------------------------------------------------------------
ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS channel text NOT NULL DEFAULT 'sms'
  CHECK (channel IN ('sms', 'telegram', 'both'));

-- Suppresses a paused campaign from being picked up again immediately after a
-- budget stop; the background worker respects it.
ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS resume_after timestamptz;

-- ---------------------------------------------------------------------------
-- Frequency cap.
--
-- Without this a contact can be texted repeatedly by consecutive campaigns,
-- which burns the daily allowance and is the fastest way to get a sender
-- number blocked. The cap is per contact across all campaigns in a window.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS send_policy (
  company_id     uuid PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
  -- 0 means no cap.
  max_per_week   integer NOT NULL DEFAULT 0,
  -- Hour of day, in the organisation's local time, before which nothing is
  -- sent. 9 means "no sends before 09:00".
  quiet_start    integer NOT NULL DEFAULT 0,
  -- Hour of day after which nothing is sent. 21 means "nothing after 21:00".
  quiet_end      integer NOT NULL DEFAULT 24,
  timezone       text NOT NULL DEFAULT 'Africa/Addis_Ababa',
  updated_at     timestamptz NOT NULL DEFAULT now()
);

INSERT INTO send_policy (company_id, max_per_week, quiet_start, quiet_end, timezone)
SELECT id, 0, 0, 24, 'Africa/Addis_Ababa' FROM companies
ON CONFLICT (company_id) DO NOTHING;

-- Contacts messaged within the cap window, used by the cap check.
CREATE INDEX IF NOT EXISTS idx_campaign_messages_buyer_recent
  ON campaign_messages (buyer_id, created_at DESC)
  WHERE buyer_id IS NOT NULL;

-- ---------------------------------------------------------------------------
-- Worker bookkeeping.
--
-- A running campaign records a heartbeat so the background worker can tell a
-- live run from one whose process died without finalising it.
-- ---------------------------------------------------------------------------
ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS worker_id text NOT NULL DEFAULT '';
ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS heartbeat_at timestamptz;

CREATE INDEX IF NOT EXISTS idx_campaigns_claimable
  ON campaigns (status, created_at)
  WHERE status IN ('queued', 'paused', 'sending');

-- A campaign whose daily allowance is spent should not be retried every poll
-- cycle. resume_after carries that decision.
CREATE INDEX IF NOT EXISTS idx_campaigns_resume
  ON campaigns (resume_after) WHERE resume_after IS NOT NULL;
