package accesstest

import (
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Provider is the provider under test, every interface over one engine.
type Provider interface {
	access.Reader
	access.RelationshipReader
	access.Writer
}

// Suite is what a provider's test supplies, which the suite can't know.
// Every field is required.
type Suite struct {
	// New returns a provider over an engine that holds the package's model.
	// Run calls it once for each case.
	New func(t *testing.T) Provider

	// NewWrongKey returns a provider over the same engine with a key the
	// engine refuses.
	NewWrongKey func(t *testing.T) Provider

	// Bulk is how many evaluations the bulk case asks in one call: more than
	// the provider sends its engine in one request.
	Bulk int
}

// Run runs every case as a subtest named for what it proves. It reaches the
// provider through [access.Authority], [access.Inspector], and
// [access.Relationships], as a consumer does. Every object a case names has an
// id no other case or run uses, and the suite leaves its relationships behind,
// so it can repeat on one engine. Run panics when a required field is missing.
func (s Suite) Run(t *testing.T) {
	t.Helper()
	switch {
	case s.New == nil:
		panic("accesstest: Suite.Run requires New")
	case s.NewWrongKey == nil:
		panic("accesstest: Suite.Run requires NewWrongKey")
	case s.Bulk < 1:
		panic("accesstest: Suite.Run requires Bulk, at least 1")
	}
	for _, c := range []struct {
		name string
		run  func(*testing.T, fronts)
	}{
		{"writes use TOUCH, and a precondition decides a write", preconditionDecides},
		{"every write returns a token, and a read at that token reflects it", tokenReflects},
		{"a bulk check answers in order, split past the provider's cap", s.bulkInOrder},
		{"a lookup keeps one limit along its cursor", lookupKeepsLimit},
		{"a read of relationships pages through a resource's own, each once", relationshipsPage},
		{"a read of relationships keeps to its limit, which can change along its token", relationshipsKeepLimit},
		{"a read of relationships reflects the last write", relationshipsReflect},
		{"a clearing removes every relationship that names an object, and no other", clearsAnObject},
		{"an unknown permission is an error", unknownPermissionFails},
		{"a mistyped id is refused, not an error", mistypedIDRefused},
		{"a wrong key is an error, not a refusal", s.wrongKeyFails},
		{"a write the engine doesn't answer is told from one it refuses", s.tellsUnansweredFromRefused},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.run(t, front(s.New(t)))
		})
	}
}

type fronts struct {
	authority     *access.Authority
	inspector     *access.Inspector
	relationships *access.Relationships
}

func front(p Provider) fronts {
	return fronts{access.New(p), access.NewInspector(p), access.NewRelationships(p)}
}
