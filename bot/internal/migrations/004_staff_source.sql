-- 004: distinguish bootstrap staff from manually granted staff
--
-- SeedStaff re-activates every id in ADMIN_TELEGRAM_IDS on every boot. Without a
-- way to tell those rows apart from staff added through /staff add, removing an
-- id from the env var could never revoke it: the next restart would silently
-- restore admin access. Recording the source lets revocation work.
ALTER TABLE staff ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'bootstrap';

-- Staff inserted from the env allowlist are 'bootstrap'; anything granted by an
-- admin via /staff add is stamped 'manual' so it is never auto-deactivated.
CREATE INDEX IF NOT EXISTS idx_staff_source ON staff (source) WHERE active = true;
