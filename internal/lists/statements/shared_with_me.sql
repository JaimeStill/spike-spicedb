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
-- The items shared with a caller: every active directory among directories and every available
-- file among files, the ids SpiceDB answered granted on for the caller, arriving as the two bound
-- arrays; nothing here reads a relationship. No entry is seen by its name alone. Names compare
-- byte by byte, so the order is the same whatever the database's collation.
SELECT d.id, d.name COLLATE "C" AS name, CAST('directory' AS text) AS kind, FALSE AS name_only
FROM blobfs_directory d
WHERE d.id = ANY (CAST({{directories}} AS uuid[]))
  AND d.status = 'active'
UNION ALL
SELECT f.id, f.name COLLATE "C", CAST('file' AS text), FALSE
FROM blobfs_file f
WHERE f.id = ANY (CAST({{files}} AS uuid[]))
  AND f.status = 'available'
