// Package postgres applies a service's changes to its access engine from
// the service's own record in PostgreSQL, so the engine's relationships
// converge on that record however late, often, or out of order a change is
// applied. It names no table, relation, or engine, and has no migration: the
// service supplies a function that reads an item's record and returns the
// relationships the record requires.
//
// The package exports:
//
//   - [Applier], which applies changes, built by [New], with the startup
//     check [Applier.Verify], the apply [Applier.Apply], the clearing of an
//     item whose record is gone [Applier.Clear], the event handler
//     [Applier.Handle], and the handler's bound [Applier.HandleBound].
//   - [Options] sets the Applier's timeout and the handler's delay.
//   - [State] is the service's function that reads an item's record.
//   - [Change] names the item to apply, the relationships it left, and the
//     subject it is narrowed to, if any.
//   - [ErrOtherItem] refuses a relationship that isn't the item's.
//
// # Construction
//
// The composition root builds one Applier over the pool it opened and the
// front it writes relationships through, and verifies it before serving:
//
//	db := sqlate.Wrap(pool, dialect)
//	applier := postgres.New(db, relationships, state, postgres.Options{})
//	err := applier.Verify(ctx)
//
// # Reliability
//
// The service commits each change to its record with an event whose data is
// the [Change], then calls Apply. A relay over the committed events calls
// Handle with each one, at least once, which applies the change of a request
// that stopped or failed first and corrects a timed-out write that landed
// late. Apply and Handle take the same path, so neither can undo a later
// change. A write that reaches the engine after Handle has run is not
// corrected until the item is next applied.
//
// Once the service has committed that an item is gone, it calls Clear, which
// takes the same lock as an apply. No event carries a clearing, so the service
// repeats one that failed.
package postgres
