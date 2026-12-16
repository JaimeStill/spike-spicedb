// Package tree is the system of record in PostgreSQL: blobfs's tree of
// directories and files, and the spike's record of which directories are
// restricted.
//
//   - Service reads and writes the tree, built by New over the composition
//     root's pool. Its Start brings blobfs's schema, go-messaging's, and the
//     spike's own to their latest migrations, and its DB is the session other
//     packages' statements read the tree through and its changes begin
//     transactions on.
//   - Placement is where a directory or a file is, at which version, and
//     whether it is being deleted or is restricted.
//   - SweepOptions are what one pass of the Service's Sweep does.
//   - ErrStale refuses to hold an item that changed after its version was
//     read, and ErrVersionMismatch to move, rename, or delete an item that is
//     not at the version given.
//   - Source and Table name the spike's migration set and its history table,
//     which sit above blobfs's set and go-messaging's.
//
// CreateDirectory, CreateFile, MoveDirectory, MoveFile, DeleteFile, PurgeFile,
// DeleteDirectory, Placement, FilePlacement, LockTree, Level, Height, Hold,
// HoldAtAnyVersion, HoldFile, Restrict, and Unrestrict run on the session the
// caller passes, so a change guards its items and records its event in one
// transaction. go-messaging's tables hold those events; the package creates them
// and never writes them.
//
// blobfs's tables are blobfs's: the package writes them only through
// blobfs's store, never alters them, and keys spike_restricted_directory to
// blobfs_directory. A directory without a row there inherits access. The record
// of the tree holds no SpiceDB relationship; the changes package derives an
// item's from its Placement. Four more tables of the set are other packages',
// each alone in reading and writing its own: spike_access_log is the sharing
// package's, and spike_group, spike_nested_group, and spike_deleted_group are the
// groups package's.
//
// A delete takes two steps. DeleteFile marks the file, and PurgeFile removes its
// row once the caller has cleared what depends on it. DeleteDirectory marks a
// directory and all it holds, and Sweep clears and removes them. Sweep also
// finishes the files' deletes that stopped in between, and the creations that
// never finished.
//
// EnsureFile discards a file's contents, since no check reads them, and
// CreateFile takes none.
package tree
