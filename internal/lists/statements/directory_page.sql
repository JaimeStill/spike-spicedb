--| tier: native
--| native: COLLATE "C", PostgreSQL's byte-order collation, and = ANY over a bound uuid[] array.
--| [native]: Port: a binary collation (Latin1_General_BIN2 in SQL Server, utf8mb4_bin in MySQL,
--| [native]: BINARY in SQLite), and IN over the ids a table-valued parameter (SQL Server) or
--| [native]: JSON_TABLE over a bound JSON array (MySQL, Oracle) yields.
--| key: kind, id
--| field: id uuid not null
--| field: name text not null
--| field: kind text not null
--| field: name_only boolean not null
-- The entries a caller may see in the directory with directory_id: every active subdirectory that
-- inherits, every restricted one among opened, every restricted one among name_only, marked as
-- seen by its name alone, and every available file. The caller's SpiceDB answers arrive as the two
-- bound arrays; nothing here reads a relationship. Names compare byte by byte, so the order is the
-- same whatever the database's collation.
SELECT d.id, d.name COLLATE "C" AS name, CAST('directory' AS text) AS kind,
  (r.directory_id IS NOT NULL AND d.id = ANY (CAST({{name_only}} AS uuid[]))) AS name_only
FROM blobfs_directory d
LEFT JOIN spike_restricted_directory r ON r.directory_id = d.id
WHERE d.parent_id = {{directory_id:uuid}}
  AND d.status = 'active'
  AND (r.directory_id IS NULL
    OR d.id = ANY (CAST({{opened}} AS uuid[]))
    OR d.id = ANY (CAST({{name_only}} AS uuid[])))
UNION ALL
SELECT f.id, f.name COLLATE "C", CAST('file' AS text), FALSE
FROM blobfs_file f
WHERE f.directory_id = {{directory_id:uuid}}
  AND f.status = 'available'
