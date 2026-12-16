--| tier: native
--| native: a DELETE with RETURNING in a common table expression, whose row the INSERT reads. Port:
--| [native]: DELETE with OUTPUT INTO (SQL Server), or a delete and then an insert when it removed a
--| [native]: row (MySQL, Oracle, SQLite).
--| transaction: required
-- Deletes the group with id, and records that its cleanup is due. The table's foreign keys delete
-- each record that it is inside another group, or that another is inside it. A missing group adds no
-- row.
WITH deleted AS (
    DELETE FROM spike_group
    WHERE id = {{id:uuid}}
    RETURNING id
)
INSERT INTO spike_deleted_group (group_id)
SELECT d.id
FROM deleted d
