--| tier: standard
-- The parent, name, and version of the directory with id, and whether it is being deleted and is
-- restricted, read in one statement so all come from one snapshot.
SELECT d.id, d.parent_id, d.name, d.version, d.status = 'deleting', r.directory_id IS NOT NULL
FROM blobfs_directory d
LEFT JOIN spike_restricted_directory r ON r.directory_id = d.id
WHERE d.id = {{id:uuid}}
