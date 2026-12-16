--| tier: standard
-- The id and the name of the group with id. A missing group yields no row.
SELECT g.id, g.name
FROM spike_group g
WHERE g.id = {{id:uuid}}
