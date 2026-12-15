--| tier: native
--| native: ILIKE with ESCAPE, PostgreSQL's case-insensitive LIKE; COLLATE "C", PostgreSQL's
--| [native]: byte-order collation; and = ANY over a bound uuid[] array.
--| [native]: Port: LIKE over LOWER of both sides (SQL Server, MySQL, Oracle, SQLite), a binary
--| [native]: collation (Latin1_General_BIN2 in SQL Server, utf8mb4_bin in MySQL, BINARY in
--| [native]: SQLite), and IN over the ids a table-valued parameter (SQL Server) or JSON_TABLE over
--| [native]: a bound JSON array (MySQL, Oracle) yields.
--| key: kind, id
--| field: id uuid not null
--| field: name text not null
--| field: kind text not null
--| field: name_only boolean not null
-- The items a caller's search finds: every viewed directory, every available file in a viewed
-- directory or among files, the ids SpiceDB answered granted on, and, marked as seen by its name
-- alone, every restricted managed directory that is not viewed, each whose name matches pattern
-- case-insensitively. pattern arrives bound with its own %, _, and \ escaped by \, between two
-- wildcards, so it matches a substring literally. The caller's SpiceDB answers arrive as the bound
-- arrays the hierarchy query starts from; nothing here reads a relationship. Names compare byte by
-- byte, so the order is the same whatever the database's collation.
{{> lists.reached_directories}}
SELECT d.id, d.name COLLATE "C" AS name, CAST('directory' AS text) AS kind, FALSE AS name_only
FROM blobfs_directory d
JOIN viewed v ON v.id = d.id
WHERE d.name ILIKE {{pattern:text}} ESCAPE '\'
UNION ALL
SELECT d.id, d.name COLLATE "C", CAST('directory' AS text), TRUE
FROM blobfs_directory d
JOIN managed m ON m.id = d.id
JOIN spike_restricted_directory r ON r.directory_id = d.id
WHERE d.name ILIKE {{pattern:text}} ESCAPE '\'
  AND NOT EXISTS (SELECT 1 FROM viewed v WHERE v.id = d.id)
UNION ALL
SELECT f.id, f.name COLLATE "C", CAST('file' AS text), FALSE
FROM blobfs_file f
WHERE f.name ILIKE {{pattern:text}} ESCAPE '\'
  AND f.status = 'available'
  AND (f.directory_id IN (SELECT v.id FROM viewed v) OR f.id = ANY (CAST({{files}} AS uuid[])))
