--| tier: native
--| native: = ANY over a bound uuid[] array.
--| [native]: Port: IN over the ids a table-valued parameter (SQL Server) or JSON_TABLE over a bound
--| [native]: JSON array (MySQL, Oracle) yields.
-- The hierarchy query over blobfs's parent_id: two recursive tables of active directory ids, for
-- an including statement to open WITH. viewed starts at every active directory among directories,
-- the ids SpiceDB answered granted on for the caller, and descends into every active child that
-- has no restriction row, so it stops at a restricted directory that is not itself among
-- directories: the directories the caller may view. managed starts at every active directory
-- among owned, the ids SpiceDB answered owned on, and descends into every active child,
-- restricted or not, as manage does. UNION, not UNION ALL, discards a directory a walk has
-- visited, so each id appears once and a walk terminates on a cycle in the tree. Nothing here
-- reads a relationship.
WITH RECURSIVE viewed (id) AS (
    SELECT d.id
    FROM blobfs_directory d
    WHERE d.id = ANY (CAST({{directories}} AS uuid[]))
      AND d.status = 'active'
  UNION
    SELECT c.id
    FROM blobfs_directory c
    JOIN viewed v ON c.parent_id = v.id
    WHERE c.status = 'active'
      AND NOT EXISTS (SELECT 1 FROM spike_restricted_directory r WHERE r.directory_id = c.id)
),
managed (id) AS (
    SELECT d.id
    FROM blobfs_directory d
    WHERE d.id = ANY (CAST({{owned}} AS uuid[]))
      AND d.status = 'active'
  UNION
    SELECT c.id
    FROM blobfs_directory c
    JOIN managed m ON c.parent_id = m.id
    WHERE c.status = 'active'
)
