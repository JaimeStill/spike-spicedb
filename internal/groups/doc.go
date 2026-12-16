// Package groups is PostgreSQL's record of which groups exist and what each is
// called:
//
//   - Service creates, renames, finds, holds, and lists groups, built by New
//     over the session of the tree's database. Ensure is how a program that
//     writes a group's members or grants to the access engine itself makes the
//     group known to the service.
//   - Group is a group's record. Page asks for one page of them, by size and
//     Cursor, and Listing is the page returned.
//   - ValidateName refuses a name a group can't have, as a NameError, and
//     MaxNameLength is the longest one.
//   - ErrNotFound refuses a group the record doesn't hold, ErrNameTaken a name
//     another group has, and ErrCursor a cursor the list doesn't continue from.
//
// Who is in a group is the access engine's to say, and nothing here copies it. A
// group the engine holds and this record doesn't, such as an imported one, gives
// its members what it was granted, but the service neither grants to it nor
// changes it. The package checks no caller's permission; package items does that
// before it asks. The tree package's migrations create the table.
package groups
