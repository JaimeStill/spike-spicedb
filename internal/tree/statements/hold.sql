--| tier: native
--| native: SELECT ... FOR SHARE, which waits for a transaction that is changing the row, reads what
--| [native]: it left, and keeps later ones from changing it until this transaction ends. Holders
--| [native]: don't wait on each other. Port: the HOLDLOCK hint (SQL Server), FOR SHARE (MySQL), or
--| [native]: an UPDATE that assigns a column to itself, whose holders do wait.
--| transaction: required
-- The version of the directory with id, held until the transaction ends.
SELECT d.version
FROM blobfs_directory d
WHERE d.id = {{id:uuid}}
FOR SHARE
