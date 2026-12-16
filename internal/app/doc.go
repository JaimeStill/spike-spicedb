// Package app is the composition root of the scenario program:
//
//   - Run opens PostgreSQL's connection pool, at go-database's default
//     size, the tree and the record of groups over it, and the access
//     authority in SpiceDB, writes the schema, runs the scenario over both,
//     closes them, and returns the process's exit code.
//
// Run alone names the SpiceDB provider; the scenario reads and writes through
// go-access.
//
// The scenario writes the tree first, with its restricted directory recorded in
// PostgreSQL, and there its groups' names and which are nested, then every
// relationship in one atomic write, and checks at least as fresh as that write:
// first every permission of every user the scenario names, on every path,
// printed as a matrix, then the expected answers. It then revokes one of the
// grants, and repeats that grant's check at least as fresh as the revoke.
//
// Each step converges, so a run repeats with the same result and finishes one
// that was interrupted: blobfs ensures the directories and files, recording a
// restriction again changes nothing, nor does recording a nested group again, a
// group already recorded keeps its id, SpiceDB touches the relationships, which
// writes the revoked grant again, and deleting a grant that is already gone is
// no error. A run ends with that grant revoked. It never removes a relationship
// it no longer names; `mise run db:reset` starts over.
//
// Directories and files carry blobfs's ids in SpiceDB. A directory's id is
// minted when it is first created. A file's is fixed, because blobfs's
// Store.EnsureFile takes the id from its caller. The object store discards what
// it is given, since no check reads a file's contents. A group carries the id
// PostgreSQL holds beside its name, so the service can grant to it and change
// its members.
package app
