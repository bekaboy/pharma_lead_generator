-- 010: enforce the media references at the database.
--
-- companies.license_media_id and medicines.image_media_id were added in 006 as
-- plain uuid columns, deliberately without foreign keys so the two tables would
-- not have to agree on a delete order. The cost of that choice is that a media
-- row removed by any path other than DeleteMedia -- a direct SQL delete, a
-- cascade, a migration -- leaves the reference dangling, and every catalogue
-- browse would then render a product pointing at an image that no longer exists.
--
-- There is in fact no cycle to avoid: media references companies, and the two
-- referencing tables reference media. ON DELETE SET NULL is exactly the right
-- semantics, and it makes the invariant hold regardless of which code path
-- removes a row.
--
-- Rows whose media is already gone are nulled before the constraints are added,
-- otherwise the ALTER fails and rolls back this whole migration.

UPDATE medicines m
   SET image_media_id = NULL
 WHERE m.image_media_id IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM media md WHERE md.id = m.image_media_id);

UPDATE companies c
   SET license_media_id = NULL
 WHERE c.license_media_id IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM media md WHERE md.id = c.license_media_id);

UPDATE companies c
   SET logo_media_id = NULL
 WHERE c.logo_media_id IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM media md WHERE md.id = c.logo_media_id);

ALTER TABLE medicines DROP CONSTRAINT IF EXISTS medicines_image_media_id_fkey;
ALTER TABLE medicines ADD CONSTRAINT medicines_image_media_id_fkey
  FOREIGN KEY (image_media_id) REFERENCES media (id) ON DELETE SET NULL;

ALTER TABLE companies DROP CONSTRAINT IF EXISTS companies_license_media_id_fkey;
ALTER TABLE companies ADD CONSTRAINT companies_license_media_id_fkey
  FOREIGN KEY (license_media_id) REFERENCES media (id) ON DELETE SET NULL;

ALTER TABLE companies DROP CONSTRAINT IF EXISTS companies_logo_media_id_fkey;
ALTER TABLE companies ADD CONSTRAINT companies_logo_media_id_fkey
  FOREIGN KEY (logo_media_id) REFERENCES media (id) ON DELETE SET NULL;
