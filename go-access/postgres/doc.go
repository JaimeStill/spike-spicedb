// Package postgres applies a service's changes to its access engine from
// the service's own record in PostgreSQL, so the engine's relationships
// converge on that record however late, often, or out of order a change is
// applied. It names no table, relation, or engine, and has no migration: the
// service supplies a function that reads an item's record and returns the
// relationships the record requires.
//
// The package exports:
//
//   - [Applier], which applies changes, built by [New], with the apply
//     [Applier.Apply].
//   - [Options] sets the Applier's timeout.
//   - [State] is the service's function that reads an item's record.
//   - [Change] names the item to apply and the relationships it left.
//   - [ErrOtherItem] refuses a relationship that isn't the item's.
//
// # Construction
//
// The composition root builds one Applier over the pool it opened and the
// front it writes relationships through:
//
//	db := sqlate.Wrap(pool, dialect)
//	applier := postgres.New(db, relationships, state, postgres.Options{})
package postgres
