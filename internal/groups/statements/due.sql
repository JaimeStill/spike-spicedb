--| tier: native
--| native: make_interval, which turns a number of seconds into an interval, and LIMIT. Port: DATEADD
--| [native]: and TOP (SQL Server), DATE_SUB with LIMIT (MySQL), or NUMTODSINTERVAL with FETCH FIRST
--| [native]: (Oracle).
-- The ids of up to most deleted groups whose cleanup isn't finished, deleted at least age seconds
-- ago, in order, after the id after.
SELECT d.group_id
FROM spike_deleted_group d
WHERE d.group_id > {{after:uuid}}
  AND d.deleted_at <= now() - make_interval(secs => {{age:double precision}})
ORDER BY d.group_id
LIMIT {{most:integer}}
