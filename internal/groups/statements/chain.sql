--| tier: standard
-- What putting the group with member_id inside the group with group_id would make: whether a group
-- would be inside itself, and how many groups the longest chain through the two would hold,
-- counting both. Each walk starts at its group and follows the recorded links away from the other.
-- It holds a group once for each distance it is reached at, however many paths lead there, and
-- stops at most groups, so its work is bounded and it terminates on a cycle. The count is exact up
-- to most, and past it whenever the chain is.
WITH RECURSIVE above (id, length) AS (
    SELECT {{group_id:uuid}}, 1
  UNION
    SELECT n.group_id, a.length + 1
    FROM spike_nested_group n
    JOIN above a ON n.member_id = a.id
    WHERE a.length < {{most:integer}}
),
beneath (id, length) AS (
    SELECT {{member_id:uuid}}, 1
  UNION
    SELECT n.member_id, b.length + 1
    FROM spike_nested_group n
    JOIN beneath b ON n.group_id = b.id
    WHERE b.length < {{most:integer}}
)
SELECT EXISTS (SELECT 1 FROM beneath b WHERE b.id = {{group_id:uuid}}),
       (SELECT MAX(a.length) FROM above a) + (SELECT MAX(b.length) FROM beneath b)
