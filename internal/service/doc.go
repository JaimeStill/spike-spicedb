// Package service is the composition root of the service program. It
// describes the process as one go-core dependency graph, with one file for
// each layer:
//
//   - infrastructure.go: the lifecycle's configuration, the log, PostgreSQL's
//     pool, and the SpiceDB provider behind go-access's two fronts.
//   - domain.go: the tree, the applier, the lists, and the operations on
//     items, the startup check of their statements, and the /api mount.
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
// lists', and the items' statements are verified, and SpiceDB takes the
// schema. A step that fails stops the process, and the log names the step's
// node. The probes, /healthz and /readyz, sit outside /api and need no caller.
//
// Of the service's packages, this one alone names the SpiceDB provider.
// Everything it composes reaches SpiceDB through go-access.
package service
