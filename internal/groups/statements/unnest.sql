--| tier: standard
--| transaction: required
-- Removes the record that the group with member_id is directly inside the group with group_id.
-- Without one, nothing changes. member_id is compared as text, because the access engine can hold a
-- group whose id is no UUID, or is one in capitals, and neither is a group recorded here.
DELETE FROM spike_nested_group
WHERE group_id = {{group_id:uuid}}
  AND CAST(member_id AS text) = {{member_id:text}}
