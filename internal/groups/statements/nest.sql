--| tier: native
--| native: INSERT ... ON CONFLICT DO NOTHING, which skips a row the primary key already holds
--| [native]: without an error. Port: MERGE with only a WHEN NOT MATCHED insert (SQL Server,
--| [native]: Oracle), INSERT IGNORE (MySQL), or SQLite's own ON CONFLICT DO NOTHING.
--| transaction: required
-- Records the group with member_id as directly inside the group with group_id. One already there
-- keeps its row, so a repeat changes nothing.
INSERT INTO spike_nested_group (group_id, member_id)
VALUES ({{group_id:uuid}}, {{member_id:uuid}})
ON CONFLICT (group_id, member_id) DO NOTHING
