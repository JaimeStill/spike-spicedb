// Package access is the common access interface a service reads its
// permissions through and writes its relationships through. It follows the
// model of OpenID AuthZEN Authorization API 1.0 in Go types: a subject asks
// to take an action on a resource, and the answer is a decision. It depends
// on the standard library alone. A provider implements [Reader] and [Writer]
// over its access engine, and [RelationshipReader] for programs that administer
// access, in a sub-module that a consumer imports once, at the composition
// root, and proves it with the conformance suite in package accesstest.
//
// # Reads
//
//   - [Authority] is the front callers read through, built by [New] over a
//     Reader, with the reads [Authority.Evaluate], [Authority.Evaluations],
//     [Authority.Search], and [Authority.Gather], and the provider's bounds
//     from [Authority.Limits].
//   - [Reader] is the read interface a provider implements.
//   - [Subject] is who asks, optionally through a relation.
//   - [Action] names the permission.
//   - [Resource] is what the action targets.
//   - [Evaluation] is one question of a subject, an action, and a resource.
//   - [Search] asks for one page of resource ids by a limit and a token.
//   - [Page] is one page of ids and the token for the next.
//   - [Limits] states the provider's bounds on reads and writes.
//
// # Administration
//
// An everyday consumer holds an Authority, which offers no relationship. A
// program that shows who was granted what also holds an Inspector:
//
//   - [Inspector] is the front that reads relationships themselves, built by
//     [NewInspector] over a RelationshipReader, with the read
//     [Inspector.Relationships] and the provider's bounds from
//     [Inspector.Limits].
//   - [RelationshipReader] is the interface a provider implements for it.
//   - [Inspection] asks for one page of one resource's own relationships.
//   - [RelationshipPage] is one page of them and the token for the next.
//
// # Writes
//
//   - [Relationships] is the front callers write through, built by
//     [NewRelationships] over a Writer, with the write [Relationships.Write],
//     the removal of everything that names one object [Relationships.Clear],
//     and the provider's bounds from [Relationships.Limits].
//   - [Writer] is the write interface a provider implements.
//   - [Write] is one write of updates under preconditions.
//   - [Update] is one change to one relationship.
//   - [Operation] names the change, one of [Touch] and [Delete].
//   - [Relationship] relates a subject to a resource through a relation.
//   - [Precondition] is a requirement on one relationship.
//   - [Requirement] names it, one of [MustExist] and [MustNotExist].
//
// # Freshness
//
//   - [Freshness] is the freshness choice every read carries.
//   - [Consistency] names the choice, one of [Fastest], [AtLeastAsFresh],
//     and [FullyConsistent].
//   - [AtLeast] and [Consistent] build the choices other than the zero value.
//
// # Refusals
//
//   - [ErrNoEvaluations], [ErrLimit], [ErrTokenMismatch], [ErrInvalidToken],
//     and [ErrOverCap] refuse a read.
//   - [ErrNoUpdates], [ErrDuplicateRelationship], [ErrTooManyUpdates],
//     [ErrTooManyPreconditions], and [ErrPreconditionFailed] refuse a write.
//   - [ErrIncompleteObject] refuses a clearing.
//   - [ErrUnavailable] reports a write or a clearing that the engine didn't
//     answer.
package access
