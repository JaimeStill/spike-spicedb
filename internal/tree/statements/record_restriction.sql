--| tier: native
--| native: INSERT ... ON CONFLICT DO NOTHING, which skips a row the primary key already holds
--| [native]: without an error. Port: MERGE with only a WHEN NOT MATCHED insert (SQL Server,
--| [native]: Oracle), INSERT IGNORE (MySQL), or SQLite's own ON CONFLICT DO NOTHING.
-- Records the directory with directory_id as restricted. A directory already recorded keeps its
-- row, so a repeat changes nothing.
INSERT INTO spike_restricted_directory (directory_id)
VALUES ({{directory_id:uuid}})
ON CONFLICT (directory_id) DO NOTHING
