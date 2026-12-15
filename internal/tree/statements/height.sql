--| tier: standard
-- The height of the directory with id: how many levels of directories are beneath it, 0 for one that
-- holds none and -1 for a missing directory. The walk goes no more than most levels down, so it
-- terminates on a cycle in the tree, and the answer is most for any height from there up.
WITH RECURSIVE beneath (id, height) AS (
    SELECT d.id, 0
    FROM blobfs_directory d
    WHERE d.id = {{id:uuid}}
  UNION ALL
    SELECT c.id, b.height + 1
    FROM blobfs_directory c
    JOIN beneath b ON c.parent_id = b.id
    WHERE b.height < {{most:integer}}
)
SELECT COALESCE(MAX(b.height), -1)
FROM beneath b
