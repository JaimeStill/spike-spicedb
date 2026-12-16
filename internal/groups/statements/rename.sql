--| tier: standard
-- Gives the group with id the name. A name another group has violates the table's unique constraint,
-- and a missing group changes no row.
UPDATE spike_group
SET name = {{name}}
WHERE id = {{id:uuid}}
