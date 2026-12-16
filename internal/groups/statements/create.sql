--| tier: standard
-- Adds the group with id, named name. A name another group has violates the table's unique
-- constraint.
INSERT INTO spike_group (id, name)
VALUES ({{id:uuid}}, {{name}})
