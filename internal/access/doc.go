// Package access is the spike's client of SpiceDB, the access authority:
//
//   - Service writes the schema and then writes, imports, checks, and looks
//     up relationships, built by New.
//   - Imported reports how Service.Import wrote its relationships.
//   - ImportBatch is how many relationships a write or an import message
//     carries at most, and LookupBatch how many resources one lookup returns
//     at most.
//   - LookupPage asks for one batch of a lookup, and Found is the batch
//     returned.
//   - Relate, Object, Itself, User, and Members build the relationships and
//     their parts.
//
// Every write returns a freshness token, and every check and lookup takes
// one and answers at least as fresh as it; one given none answers with
// minimize_latency. Every lookup takes a limit.
package access
