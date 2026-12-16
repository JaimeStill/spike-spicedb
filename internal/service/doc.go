// Package service is the composition root of the service program. It
// describes the process as one go-core dependency graph, with one file for
// each layer:
//
//   - infrastructure.go: the lifecycle's configuration, the log, PostgreSQL's
//     pool, the SpiceDB provider behind go-access's three fronts, and the
//     outbox with the recorder that writes to it.
//   - domain.go: the tree, the applier, the changes, the lists, the groups, the
//     access lists with the access log, the operations on items, the startup
//     check of their statements, and the /api mount. The Inspector, which reads
//     relationships themselves, goes to package sharing alone.
//   - reactors.go: the relay, which gives each recorded change to the applier,
//     and the two sweepers, which finish the deletes that requests left: one of
//     items, which the routes wake for a directory's, and one of groups, which
//     they wake for a group's. Each logs its failures.
//   - server.go: the request edge, which names the callers, reports readiness,
//     routes, and serves.
//   - routes.go and middleware.go: the mounts, and the middleware around them.
//
// The package exports:
//
//   - App is the described service, built by New and run by its Run. Its Graph
//     and Nodes let a test replace or observe a node.
//   - Nodes holds one handle per node.
//   - AccessProvider is the SpiceDB provider, which writes the schema when it
//     starts and closes when it shuts down.
//   - Statements is the startup check of the statements.
//
// # Startup
//
// The server starts last. Before it listens, PostgreSQL's pool opens, the
// tree applies its migrations and verifies its statements, the applier's, the
// lists', the groups', the access lists' and the access log's, and the items'
// statements are verified, SpiceDB takes the schema, and then the relay and the
// sweepers start.
// A step that fails stops the process, and the log names the step's node. The
// probes, /healthz and /readyz, sit outside /api and need no caller.
//
// # Shutdown
//
// The server stops first, once the requests in hand are answered; then the
// relay, once it has finished the event in hand, and beside it the sweepers, once
// the clearing each has in hand returns; then the stores close. The shutdown timeout
// covers all of it. Run refuses, before it starts anything, a timeout shorter
// than one request and one event can take. The sweepers stop within the event's
// share.
//
// # The provider
//
// Of the service's packages, this one alone names the SpiceDB provider.
// Everything it composes reaches SpiceDB through go-access.
//
// See docs/service.md
package service
