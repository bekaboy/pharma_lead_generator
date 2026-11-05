-- 017: Telegram invite tracking and channel posting.
--
-- An SMS is the only reliable way to reach a wholesaler who has not linked
-- Telegram yet, but it can also be the bridge: a short invite link in the
-- message lets them press Start and receive future offers for free. Without a
-- record of when a contact was last invited, every campaign would append the
-- same link, which is both noisy and the fastest way to get the sender blocked.
--
-- Channel posts are a separate surface from direct messages: no per-contact
-- consent is involved, the bot only needs to be an administrator of the channel.
-- Keeping a row per post makes "what did we publish, and when" answerable.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS / CREATE TABLE IF NOT EXISTS throughout.

ALTER TABLE buyers ADD COLUMN IF NOT EXISTS telegram_invited_at timestamptz;

-- One row per channel the bot may post to. chat_id is the numeric Telegram id
-- (-100...) because a @username can be changed by its owner.
CREATE TABLE IF NOT EXISTS telegram_channels (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id  uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  chat_id     bigint NOT NULL UNIQUE,
  title       text NOT NULL DEFAULT '',
  active      boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_telegram_channels_company
  ON telegram_channels (company_id, created_at DESC);

-- An audit/record of everything published to a channel, including which
-- products it carried so a post can be tied back to the catalogue.
CREATE TABLE IF NOT EXISTS channel_posts (
  id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  channel_id           uuid NOT NULL REFERENCES telegram_channels(id) ON DELETE CASCADE,
  company_id           uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  medicine_ids         text[] NOT NULL DEFAULT '{}',
  body                 text NOT NULL DEFAULT '',
  photo_media_id       uuid REFERENCES media(id) ON DELETE SET NULL,
  telegram_message_id  bigint NOT NULL DEFAULT 0,
  posted_at            timestamptz,
  posted_by            bigint,
  created_at           timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_channel_posts_channel
  ON channel_posts (channel_id, created_at DESC);

-- The invite cooldown query scans uninvited or long-uninvited contacts.
CREATE INDEX IF NOT EXISTS idx_buyers_telegram_invited
  ON buyers (telegram_invited_at) WHERE telegram_invited_at IS NOT NULL;
