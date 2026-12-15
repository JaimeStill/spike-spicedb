// Package access is the common access interface a service reads its
// permissions through and writes its relationships through. It follows the model of OpenID AuthZEN Authorization
// API 1.0 in Go types: a subject asks to take an action on a resource, and
// the answer is a decision. It depends on the standard library alone. A
// provider implements [Reader] and [Writer] over its access engine in a
// sub-module that a consumer imports once, at the composition root; callers
// read through the [Authority] that [New] builds over a Reader, and write
// through the [Relationships] that [NewRelationships] builds over a Writer.
//
// # Reads
//
// [Authority] offers four reads: Evaluate decides one evaluation,
// Evaluations decides many in their order, Search returns the ids of one
// resource type on which a subject may take an action, a page at a time, and
// [Authority.Gather] follows a Search to its last page and returns its ids
// once each, up to a cap.
// [Authority.Limits] returns the provider's bounds. The reads exchange these
// types:
//
//   - [Subject] is who asks, optionally through a relation.
//   - [Action] names the permission.
//   - [Resource] is what the action targets.
//   - [Evaluation] is one question of a subject, an action, and a resource.
//   - [Search] asks for one page of resource ids by a limit and a token.
//   - [Page] is one page of ids and the token for the next.
//   - [Limits] states the provider's bounds on reads and writes.
//
// # Writes
//
// [Relationships] offers one write: Write applies a [Write] atomically and
// returns the provider's token for it. [Relationships.Limits] returns the
// provider's bounds. The write exchanges these types:
//
//   - [Write] is one atomic write of updates under preconditions.
//   - [Update] is one change to one relationship.
//   - [Operation] names the change, one of [Touch] and [Delete].
//   - [Relationship] relates a subject to a resource through a relation.
//   - [Precondition] is a requirement on one relationship.
//   - [Requirement] names it, one of [MustExist] and [MustNotExist].
//
// # Freshness
//
// Every read carries a [Freshness]: its zero value takes the provider's
// fastest answer, [AtLeast] answers at least as fresh as a provider's token,
// and [Consistent] answers as of the latest write. [Consistency] names the
// choice, one of [Fastest], [AtLeastAsFresh], and [FullyConsistent].
//
// # Refusals
//
// An [Authority] refuses a malformed read before any provider call, each
// with its own sentinel: [ErrNoEvaluations], [ErrLimit], [ErrTokenMismatch],
// and [ErrInvalidToken]; a gather that passes its cap is refused with
// [ErrOverCap]. A [Relationships] refuses a malformed write the
// same way, and never splits one: [ErrNoUpdates],
// [ErrDuplicateRelationship], [ErrTooManyUpdates], and
// [ErrTooManyPreconditions].
package access
