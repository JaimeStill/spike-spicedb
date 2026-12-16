// Package spicedb is the SpiceDB provider for the access package. Its
// [Client] implements access.Reader, access.RelationshipReader, and
// access.Writer over one SpiceDB, built on authzed-go. The SDK enters a
// consumer's graph only when this package is imported, once, at the composition
// root.
//
// The package exports:
//
//   - [Client], the provider, built by [New] and released by
//     [Client.Close], with the reads [Client.Evaluate],
//     [Client.Evaluations], [Client.Search], and
//     [Client.ReadRelationships], the writes [Client.Write] and
//     [Client.Clear], and its bounds from [Client.Limits].
//   - [Client.WriteSchema], the schema step the composition root runs
//     before the first read or write.
//   - [EvaluationBatch], the most evaluations one request carries.
//   - [Client.Import], the native bulk import, outside access's standard
//     tier, and [Imported], its outcome.
//
// # Construction
//
// The composition root builds one Client, writes the schema as it would run
// a migration, and fronts the Client for reads and for writes:
//
//	client, err := spicedb.New(endpoint, key)
//	if err != nil {
//		return err
//	}
//	if err := client.WriteSchema(ctx, schema.Text); err != nil {
//		return err
//	}
//	authority := access.New(client)
//	relationships := access.NewRelationships(client)
//
// A program that administers access fronts it for that too, with
// access.NewInspector(client).
//
// # Freshness
//
// access.Fastest reaches SpiceDB as minimize_latency, access.AtLeastAsFresh
// as at_least_as_fresh with its token, and access.FullyConsistent as
// fully_consistent. Any other choice is an error. The tokens are SpiceDB's
// ZedTokens. SpiceDB reads every continued page at the revision in its cursor,
// the first page's, whatever freshness the page asks for.
//
// # Errors
//
// SpiceDB's errors come back wrapped, so status.Code still reads their gRPC
// code. An object id SpiceDB has never seen is a refused evaluation, not an
// error; an unknown permission or object type, a malformed id, and a wrong
// preshared key are errors.
package spicedb
