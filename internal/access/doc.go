// Package access is the spike's client of SpiceDB, the access authority:
//
//   - Service writes the schema and then writes, imports, and checks
//     relationships, built by New.
//   - Imported reports how Service.Import wrote its relationships.
//   - ImportBatch is how many relationships a write or an import message
//     carries at most.
//   - Relate, Object, Itself, User, and Members build the relationships and
//     their parts.
//
// Every write returns a freshness token, and every check takes one and
// answers at least as fresh as it; a check given none answers with
// minimize_latency.
package access
