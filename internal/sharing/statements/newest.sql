--| tier: native
--| native: unnest over a bound text[] array, and LATERAL with LIMIT, which reads one index entry for
--| [native]: each holder. Port: CROSS APPLY with TOP over a table-valued parameter (SQL Server), or
--| [native]: LATERAL over JSON_TABLE on a bound JSON array (MySQL, Oracle).
-- The newest entry of the access log for each of holder_ids on the item, as the holder's id and its
-- role, empty for a revoke. Entries are ordered by seq alone, so the newest is the same whatever
-- order their transactions committed in. A holder with no entry yields no row.
SELECT h.id, COALESCE(n.role, '')
FROM unnest(CAST({{holder_ids}} AS text[])) AS h (id)
CROSS JOIN LATERAL (
    SELECT l.role
    FROM spike_access_log l
    WHERE l.item_id = {{item_id:uuid}}
      AND l.item_type = {{item_type:text}}
      AND l.holder_type = {{holder_type:text}}
      AND l.holder_id = h.id
    ORDER BY l.seq DESC
    LIMIT 1
) n
