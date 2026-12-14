// Package app is the composition root of the scenario program:
//
//   - Run opens the tree in PostgreSQL and the access authority in SpiceDB,
//     runs the scenario over both, and returns the process's exit code.
//
// The scenario writes the tree first, then every relationship in one atomic
// write, and checks at least as fresh as that write. Each step converges, so
// a run repeats with the same result and finishes one that was interrupted:
// blobfs ensures the directories and files, and SpiceDB touches the
// relationships. A run adds relationships and never removes one it no longer
// names; `mise run db:reset` starts over.
//
// Directories and files carry blobfs's ids in SpiceDB. A directory's id is
// minted when it is first created. A file's is fixed, because blobfs's
// Store.EnsureFile takes the id from its caller. The object store discards
// what it is given, since no check reads a file's contents.
package app
