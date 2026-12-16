--| tier: native
--| native: CYCLE, PostgreSQL's form of the SQL standard's cycle clause, which stops the walk at a
--| [native]: directory it has visited. Port: a path column the recursive term tests (SQL Server,
--| [native]: MySQL, SQLite), or Oracle's own CYCLE clause.
-- The directories whose grants can reach the item with id: the item itself when kind is directory,
-- or the directory that holds it when kind is file, then each directory above, nearest first, each
-- with whether it is restricted. One statement reads them all, so they come from one snapshot. An
-- item that is missing, pending, or being deleted yields no row.
WITH RECURSIVE above (id, parent_id, distance) AS (
    SELECT d.id, d.parent_id, 0
    FROM blobfs_directory d
    WHERE ({{kind:text}} = 'directory' AND d.id = {{id:uuid}} AND d.status = 'active')
       OR ({{kind:text}} = 'file' AND d.id = (
            SELECT f.directory_id FROM blobfs_file f WHERE f.id = {{id:uuid}} AND f.status = 'available'))
  UNION ALL
    SELECT p.id, p.parent_id, a.distance + 1
    FROM blobfs_directory p
    JOIN above a ON a.parent_id = p.id
) CYCLE id SET repeated USING path
SELECT a.id, r.directory_id IS NOT NULL
FROM above a
LEFT JOIN spike_restricted_directory r ON r.directory_id = a.id
WHERE NOT a.repeated
ORDER BY a.distance
