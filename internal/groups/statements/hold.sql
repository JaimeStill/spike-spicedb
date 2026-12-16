--| tier: native
--| native: SELECT ... FOR KEY SHARE, which waits for a transaction that is deleting the row or
--| [native]: changing a unique column of it, here the name, and keeps later ones from doing so until
--| [native]: this transaction ends. Holders don't wait on each other. Port: the HOLDLOCK hint (SQL
--| [native]: Server), FOR SHARE (MySQL), or an UPDATE that assigns a column to itself, whose holders
--| [native]: do wait.
--| transaction: required
-- The id of the group with id, held until the transaction ends. A missing group yields no row.
SELECT g.id
FROM spike_group g
WHERE g.id = {{id:uuid}}
FOR KEY SHARE
