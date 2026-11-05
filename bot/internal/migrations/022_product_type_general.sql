-- 022: an explicit "general" product type.
--
-- The builder now distinguishes "no type" from "medicine". Skipping the type
-- question must not silently record a medicine, so the allowed values grow by
-- one. The constraint is dropped first so a retry of a partially applied file
-- is safe.

ALTER TABLE medicines DROP CONSTRAINT IF EXISTS medicines_product_type_check;
ALTER TABLE medicines ADD CONSTRAINT medicines_product_type_check
  CHECK (product_type IN ('medicine', 'equipment', 'general'));
