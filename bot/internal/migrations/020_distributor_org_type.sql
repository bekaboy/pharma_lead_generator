-- 020: allow the operator's own organisation to be marked as a distributor.
--
-- OrgTypeOptions already offers "distributor", and ValidSenderOrgType accepts
-- it, but the companies check constraint still only allowed '', 'wholesale'
-- and 'import'. Saving the wizard's distributor choice therefore failed at the
-- database even though the UI said it succeeded.
--
-- Idempotent: drop and recreate the named constraint.
ALTER TABLE companies DROP CONSTRAINT IF EXISTS companies_org_type_check;
ALTER TABLE companies ADD CONSTRAINT companies_org_type_check
  CHECK (org_type IN ('', 'wholesale', 'import', 'distributor'));
