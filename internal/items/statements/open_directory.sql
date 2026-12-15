--| tier: standard
-- The record of the active directory with id, with whether it is restricted, read in one statement
-- so both come from one snapshot. A directory being deleted yields no row, as a missing one does.
SELECT d.id, d.parent_id, d.name, d.version, r.directory_id IS NOT NULL
FROM blobfs_directory d
LEFT JOIN spike_restricted_directory r ON r.directory_id = d.id
WHERE d.id = {{id:uuid}}
  AND d.status = 'active'
