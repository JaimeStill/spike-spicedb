// Package sweeper wires the passes that finish deletes to go-database's sweeper:
// blobfs's, over directories and files, and package groups's, over groups. So a
// delete whose request stopped or failed is still finished, as is a directory's,
// whose request leaves it all to the sweeper. Each item's relationships are
// cleared, then its row goes. Each deleted group's are cleared again, then it is
// forgotten.
//
//   - Sweeper runs the passes as a lifecycle component, at start, when Nudge
//     wakes it, and at each interval. New builds the items' over its
//     Dependencies: PostgreSQL's pool, a Tree, a Clearer, and the log. NewGroups
//     builds the groups' over its GroupDependencies, with Groups in place of the
//     Tree. Policy holds how often one runs, how much a pass does, how old a
//     delete must be, and its share of a shutdown.
//   - Tree is the record of the tree with its sweep, package tree's Service in
//     a running program.
//   - Groups is the record of the deleted groups with its sweep, package
//     groups's Service in a running program.
//   - Clearer is what removes an item's or a group's relationships,
//     go-access/postgres's Applier in a running program.
//   - ErrPool refuses a pool too small for a pass.
//
// A sweeper reads what to do from the rows themselves, so it needs no event, and
// a delete it can't finish holds up none of the relay's. The items' and the
// groups' are two sweepers, so neither holds up the other. Sweepers of one kind
// over one database take turns: one whose turn another has skips it.
//
// See docs/libraries.md
package sweeper
