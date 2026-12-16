--| tier: native
--| native: INSERT ... ON CONFLICT DO UPDATE with RETURNING, which yields the row whether it was
--| [native]: added or already there. Port: MERGE with OUTPUT (SQL Server), or an insert that skips
--| [native]: a duplicate, then a read by name (MySQL, Oracle).
-- The id and the name of the group named name, added under id when no group has the name. One that
-- does keeps its own id.
INSERT INTO spike_group (id, name)
VALUES ({{id:uuid}}, {{name}})
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING id, name
