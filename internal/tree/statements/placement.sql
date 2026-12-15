--| tier: standard
-- The parent of the directory with id, and whether it is restricted, read in one statement so both
-- come from one snapshot.
SELECT d.id, d.parent_id, r.directory_id IS NOT NULL
FROM blobfs_directory d
LEFT JOIN spike_restricted_directory r ON r.directory_id = d.id
WHERE d.id = {{id:uuid}}
