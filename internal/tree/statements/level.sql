--| tier: standard
-- The level of the directory with id: how many directories below the root it is, 0 for the root
-- itself and -1 for a missing directory. UNION, not UNION ALL, discards a directory the walk has
-- visited, so the walk terminates on a cycle in the tree.
WITH RECURSIVE above (id, parent_id) AS (
    SELECT d.id, d.parent_id
    FROM blobfs_directory d
    WHERE d.id = {{id:uuid}}
  UNION
    SELECT p.id, p.parent_id
    FROM blobfs_directory p
    JOIN above a ON a.parent_id = p.id
)
SELECT COUNT(*) - 1
FROM above
