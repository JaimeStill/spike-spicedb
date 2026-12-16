--| tier: standard
-- Removes the record that the deleted group with id needs its cleanup. Without one, nothing changes.
DELETE FROM spike_deleted_group
WHERE group_id = {{id:uuid}}
