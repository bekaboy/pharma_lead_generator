-- 013: import batches, so a catalogue upload can be previewed and undone.
--
-- Importing a supplier catalogue is a bulk write over hundreds of rows, and the
-- first thing that goes wrong is a file that is right for 200 products and wrong
-- for 200 more. Writing it straight through means the mistake is only visible
-- after it is committed.
--
-- An import is therefore staged: the parsed rows and the action each one implies
-- are recorded first, shown to the operator, and applied only on confirmation.
--
-- The previous value of every updated row is captured at stage time, which is
-- what makes a committed import reversible. Without it an import can be undone
-- only by restoring a database backup.
--
-- Idempotent: CREATE TABLE/INDEX IF NOT EXISTS throughout.

CREATE TABLE IF NOT EXISTS import_batches (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  company_id   uuid REFERENCES companies(id) ON DELETE CASCADE,
  -- products or contacts.
  kind         text NOT NULL CHECK (kind IN ('products', 'contacts')),
  file_name    text NOT NULL DEFAULT '',
  -- staged, committed or discarded.
  status       text NOT NULL DEFAULT 'staged'
                 CHECK (status IN ('staged', 'committed', 'discarded')),

  added        integer NOT NULL DEFAULT 0,
  updated      integer NOT NULL DEFAULT 0,
  unchanged    integer NOT NULL DEFAULT 0,
  errors       integer NOT NULL DEFAULT 0,

  created_by   bigint NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  committed_at timestamptz
);

CREATE INDEX IF NOT EXISTS idx_import_batches_company
  ON import_batches (company_id, created_at DESC);

-- Staged batches the operator has not yet confirmed.
CREATE INDEX IF NOT EXISTS idx_import_batches_staged
  ON import_batches (created_at) WHERE status = 'staged';

-- One row per parsed record, with the action it implies and, for an update, the
-- values it would overwrite.
--
-- previous is what makes a rollback possible: it holds the row's state before
-- this import touched it. For an insert it is null, and the rollback deletes the
-- row instead.
CREATE TABLE IF NOT EXISTS import_batch_rows (
  id          bigserial PRIMARY KEY,
  batch_id    uuid NOT NULL REFERENCES import_batches(id) ON DELETE CASCADE,
  row_number  integer NOT NULL,
  -- The upsert key: the normalised product name, or the normalised phone number.
  key         text NOT NULL,

  -- new: the row to insert, updated: the row to update, unchanged: no write,
  -- error: the row could not be applied.
  action      text NOT NULL CHECK (action IN ('new', 'updated', 'unchanged', 'error')),

  -- The values to write.
  payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
  -- The values that would be overwritten, for rollback.
  previous    jsonb,
  error       text NOT NULL DEFAULT '',

  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_import_batch_rows_batch
  ON import_batch_rows (batch_id, row_number);

-- One row per key per batch, so a file containing the same product twice
-- reports the duplicate rather than applying it twice.
CREATE UNIQUE INDEX IF NOT EXISTS idx_import_batch_rows_unique
  ON import_batch_rows (batch_id, key);

-- A staged batch is a claim on nothing until it is committed, but it does hold
-- rows. Expire abandoned ones so a batch left staged by an interrupted upload
-- does not sit forever.
CREATE INDEX IF NOT EXISTS idx_import_batches_abandoned
  ON import_batches (created_at) WHERE status = 'staged';
