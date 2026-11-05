-- 023: equipment-name search uses the same trigram path as the other names.
--
-- Product search now includes equipment_name; without this index that branch
-- would fall back to a sequential scan on the medicines table.

CREATE INDEX IF NOT EXISTS idx_medicines_equipment_name_trgm
  ON medicines USING gin (equipment_name gin_trgm_ops);
