// Package sweeper wires blobfs's sweep to go-database's sweeper, so a delete
// whose request stopped or failed is still finished, as is a directory's, whose
// request leaves it all to the sweeper: each item's relationships are cleared,
// then its row goes.
//
//   - Sweeper runs the passes as a lifecycle component, at start, when
//     Nudge wakes it, and at each interval. New builds it over its
//     Dependencies: PostgreSQL's pool, a Tree, a Clearer, and the log. Policy holds
//     how often it runs, how much a pass does, and its share of a shutdown.
//   - Tree is the record of the tree with its sweep, package tree's Service in
//     a running program.
//   - Clearer is what removes an item's relationships, go-access/postgres's
//     Applier in a running program.
//   - ErrPool refuses a pool too small for a pass.
//
// The sweeper reads what to do from the rows themselves, so it needs no event,
// and a delete it can't finish holds up none of the relay's. Sweepers over one
// database take turns: one whose turn another has skips it.
//
// See docs/libraries.md
package sweeper
