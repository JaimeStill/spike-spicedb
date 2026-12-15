// Package tree is the system of record in PostgreSQL: blobfs's tree of
// directories and files, and the spike's record of which directories are
// restricted.
//
//   - Service brings blobfs's schema and the spike's own to their latest
//     migrations, and reads and writes both, built by New over the
//     composition root's pool; its DB is the session other packages'
//     statements read the tree through.
//   - Source and Table name the spike's migration set and its history table,
//     which sit above blobfs's set.
//
// blobfs's tables are blobfs's: the package writes them only through
// blobfs's store, never alters them, and keys its one table,
// spike_restricted_directory, to blobfs_directory. A directory without a row
// there inherits access. The record holds no SpiceDB relationship; the
// changes package orders each restriction's write against SpiceDB's.
//
// A file's contents are discarded, since no check reads them.
package tree
