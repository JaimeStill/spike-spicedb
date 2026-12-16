--| tier: standard
-- Whether the group with member_id is recorded as directly inside the group with group_id.
-- member_id is compared as text, as unnest compares it.
SELECT EXISTS (
    SELECT 1
    FROM spike_nested_group n
    WHERE n.group_id = {{group_id:uuid}}
      AND CAST(n.member_id AS text) = {{member_id:text}}
)
