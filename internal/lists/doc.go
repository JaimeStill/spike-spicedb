// Package lists builds exact lists of the tree from the caller's answers
// from SpiceDB and the tree in PostgreSQL:
//
//   - Service lists a directory's page, what is shared with the caller,
//     and what the caller's search finds, built by New over a session and
//     go-access's Authority, which it asks about the caller.
//   - Page asks for one page of a list, by size and Cursor, within
//     DefaultPageSize and MaxPageSize; Listing is the page returned, of
//     Entry items, each of a Kind, KindDirectory or KindFile.
//   - ListOptions configures one request: the freshness of the
//     authority's answers, whether a directory's page skips its check of the
//     directory, and the most grants a shared list or a search takes,
//     DefaultMaxGrants by default.
//   - ErrUnanswered reports that the authority failed to answer.
//   - ErrNotFound refuses a list the caller may not see, ErrCursor a cursor
//     another list issued, ErrPageSize a size out of range, and
//     ErrTooManyGrants a caller with more grants, or more owned
//     directories, than a shared list or a search takes.
//
// A list asks SpiceDB about the caller first, then reads PostgreSQL with
// the answers bound as arguments, so the page, its order, and its exact
// total come from one statement and one snapshot. Nothing stores the
// answers past the request, and nothing copies a relationship into the
// database. Every request answers as access.Fastest does unless its options
// carry another freshness, and every lookup takes a limit.
package lists
