--| tier: standard
-- The id of every active restricted directory directly in the directory with directory_id, in no
-- set order: the children a caller's directory page asks SpiceDB about.
SELECT d.id
FROM blobfs_directory d
JOIN spike_restricted_directory r ON r.directory_id = d.id
WHERE d.parent_id = {{directory_id:uuid}}
  AND d.status = 'active'
