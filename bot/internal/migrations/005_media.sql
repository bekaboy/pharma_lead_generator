-- 005: media library for company licences and product images.
--
-- One table covers both rather than separate licence/image tables, so adding a
-- third document kind later is a CHECK edit instead of a migration.
--
-- Files live in Cloudflare R2. object_key is the R2 key and is the only source
-- of truth: it never contains the operator-supplied filename, which is held
-- separately in file_name purely for display. Using the raw name in a key
-- invites collisions between two organisations uploading "license.pdf" and
-- gives path traversal a foothold.
--
-- public is false for licences (sensitive: a distributor's import permit) and
-- true for product images, which must render inside Telegram messages via
-- R2_PUBLIC_URL. Reads of a private object go through a short-lived presigned
-- URL rather than a stored permanent link, because the link expires.
--
-- Idempotent: CREATE ... IF NOT EXISTS throughout.

CREATE TABLE IF NOT EXISTS media (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id   uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,

  -- owner_type/owner_id is a soft polymorphic reference rather than two
  -- nullable foreign keys, so one index serves both and adding an owner kind
  -- later does not need another table.
  owner_type   text NOT NULL CHECK (owner_type IN ('company', 'medicine')),
  owner_id     uuid NOT NULL,

  kind         text NOT NULL CHECK (
                 kind IN ('license', 'certificate', 'product_image', 'product_image_thumb', 'other')
               ),

  file_name    text NOT NULL,
  object_key   text NOT NULL,
  mime_type    text NOT NULL,
  size_bytes   bigint NOT NULL DEFAULT 0,
  public       boolean NOT NULL DEFAULT false,

  -- Licence expiry. Drives the /licenses view that flags permits expiring
  -- within 90 days; unused for images.
  expires_at   timestamptz,

  caption      text NOT NULL DEFAULT '',
  uploaded_by  bigint NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now()
);

-- Browse a catalogue or an organisation's documents.
CREATE INDEX IF NOT EXISTS idx_media_owner
  ON media (owner_type, owner_id, created_at DESC);

-- The licence-expiry report orders on this.
CREATE INDEX IF NOT EXISTS idx_media_license_expiry
  ON media (expires_at) WHERE kind IN ('license', 'certificate') AND expires_at IS NOT NULL;

-- Every org in one query, and the "organisation has no licence yet" check.
CREATE INDEX IF NOT EXISTS idx_media_company
  ON media (company_id, kind);

-- Serves the presigned lookups by key and keeps keys unique.
CREATE UNIQUE INDEX IF NOT EXISTS idx_media_object_key ON media (object_key);

-- ---------------------------------------------------------------------------
-- Thumbnails.
--
-- A catalogue with tens of thousands of products cannot be browsed as
-- full-size images: the grid is unusably slow and the API responses are large.
-- product_image_thumb rows hold a ~320px derivative used for browsing; the
-- product_image row holds the original and is used on the detail view.
-- ---------------------------------------------------------------------------
