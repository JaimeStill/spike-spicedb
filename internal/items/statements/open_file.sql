--| tier: standard
-- The record of the available file with id. A file still pending or being deleted yields no row, as
-- a missing one does.
SELECT f.id, f.directory_id, f.name, f.version, f.content_type, f.size
FROM blobfs_file f
WHERE f.id = {{id:uuid}}
  AND f.status = 'available'
