--| tier: native
--| native: SELECT ... FOR KEY SHARE, which waits for a transaction that is deleting the row, and
--| [native]: keeps later ones from deleting it until this transaction ends. Holders don't wait on
--| [native]: each other. Port: the HOLDLOCK hint (SQL Server), FOR SHARE (MySQL), or an UPDATE that
--| [native]: assigns a column to itself, whose holders do wait.
--| transaction: required
-- The id of the group with id, held until the transaction ends. A missing group yields no row.
SELECT g.id
FROM spike_group g
WHERE g.id = {{id:uuid}}
FOR KEY SHARE
