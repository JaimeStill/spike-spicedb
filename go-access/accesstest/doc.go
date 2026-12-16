// Package accesstest is the conformance suite for an access provider. It
// imports nothing outside the standard library and the base module, and it
// holds no provider of its own.
//
// The package exports:
//
//   - [Suite], what a provider's test supplies, whose [Suite.Run] runs every
//     case.
//   - [Provider], the access.Reader, access.RelationshipReader, and
//     access.Writer under test.
//
// # The model
//
// Each provider writes this model in its own schema language, and the
// suite's New returns a provider that already holds it:
//
//   - user is an object type with no relations.
//   - group is an object type with one relation, member, which holds users.
//   - document is an object type with two relations: viewer, which holds users
//     and the members of groups, and author, which holds users. It has one
//     permission, view, which every viewer has and no one else does.
//
// The model has no relation or permission named unknown: the suite asks for
// it and expects an error.
//
// # Running the suite
//
// A provider runs the suite from its own test against its real engine:
//
//	func TestConformance(t *testing.T) {
//		accesstest.Suite{
//			New:         func(t *testing.T) accesstest.Provider { return connect(t, key) },
//			NewWrongKey: func(t *testing.T) accesstest.Provider { return connect(t, "wrong") },
//			Bulk:        provider.EvaluationBatch + 1,
//		}.Run(t)
//	}
package accesstest
