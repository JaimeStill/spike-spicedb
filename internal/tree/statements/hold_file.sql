--| tier: native
--| native: SELECT ... FOR SHARE, which waits for a transaction that is changing the row, reads what
--| [native]: it left, and keeps later ones from changing it until this transaction ends. Holders
--| [native]: don't wait on each other. Port: the HOLDLOCK hint (SQL Server), FOR SHARE (MySQL), or
--| [native]: an UPDATE that assigns a column to itself, whose holders do wait.
--| transaction: required
-- The version of the file with id, held until the transaction ends.
SELECT f.version
FROM blobfs_file f
WHERE f.id = {{id:uuid}}
FOR SHARE
