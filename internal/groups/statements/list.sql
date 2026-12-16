--| tier: native
--| native: COLLATE "C", PostgreSQL's byte-order collation. Port: a binary collation
--| [native]: (Latin1_General_BIN2 in SQL Server, utf8mb4_bin in MySQL, BINARY in SQLite).
--| key: id
--| field: id uuid not null
--| field: name text not null
-- Every group's id and name. Names compare byte by byte, so the order is the same whatever the
-- database's collation.
SELECT g.id, g.name COLLATE "C" AS name
FROM spike_group g
