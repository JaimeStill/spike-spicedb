// Package lists builds exact lists of the tree from the caller's answers
// from SpiceDB and the tree in PostgreSQL:
//
//   - Service lists a directory's page, built by New over a session and an
//     Authority, the access authority it asks.
//   - Page asks for one page of a list, by size and Cursor, within
//     DefaultPageSize and MaxPageSize; Listing is the page returned, of
//     Entry items, each of a Kind, KindDirectory or KindFile.
//   - ListOptions configures one request: the freshness of SpiceDB's
//     answers.
//   - ErrNotFound refuses a list the caller may not see, ErrCursor a cursor
//     another list issued, and ErrPageSize a size out of range.
//
// A list asks SpiceDB about the caller first, then reads PostgreSQL with
// the answers bound as arguments, so the page, its order, and its exact
// total come from one statement and one snapshot. Nothing stores the
// answers past the request, and nothing copies a relationship into the
// database. Every request answers with minimize_latency unless its options
// carry a token.
package lists
