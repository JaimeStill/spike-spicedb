// Package groups is PostgreSQL's record of which groups exist, what each is
// called, and which are inside which:
//
//   - Service creates, renames, finds, holds, lists, and deletes groups, and
//     nests one in another and takes it out, built by New over the tree's
//     database. Ensure and EnsureNested are how a program that writes to the
//     access engine itself makes a group, and a group inside another, known to
//     the service.
//   - Group is a group's record. Page asks for one page of them, by size and
//     Cursor, and Listing is the page returned.
//   - SweepOptions are what one pass of the Service's Sweep does.
//   - ValidateName refuses a name a group can't have, as a NameError, and
//     MaxNameLength is the longest one. MaxChain is the most groups in one chain
//     of nested groups.
//   - ErrNotFound refuses a group the record doesn't hold, ErrNameTaken a name
//     another group has, and ErrCursor a cursor the list doesn't continue from.
//     ErrCycle refuses a group inside itself, and ErrChainTooLong a chain past
//     MaxChain.
//
// Which users are in a group is the access engine's to say, and nothing here
// copies it. Which groups are is decided here, and package changes derives the
// engine's memberships between groups from it, as it derives an item's links
// from the tree. Only Nest reads the record to refuse a change; no access
// decision and no list does.
//
// Deleting a group leaves a row that says its cleanup in the access engine is
// due. Sweep does that cleanup again and removes the row, so a delete whose own
// cleanup failed is still finished.
//
// A group the engine holds and this record doesn't, such as an imported one,
// gives its members what it was granted, but the service neither grants to it
// nor changes its members. A nesting that only the engine holds works too, and
// the service can remove it, but it counts toward no limit. The package checks
// no caller's permission; package items does that before it asks. The tree
// package's migrations create the tables.
package groups
