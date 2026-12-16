package access

import "context"

// Writer is the write interface a provider implements over its access
// engine, apart from [Reader] so a consumer can depend on either alone.
// Callers reach it through a [Relationships], which refuses a malformed
// write, and the clearing of an incomplete object, before the Writer sees it.
//
// A write or a clearing that the engine doesn't answer, one whose context runs
// out of time included, returns an error matching [ErrUnavailable]. One that
// the engine answers with a refusal doesn't match it.
type Writer interface {
	// Write applies the write atomically and returns the provider's opaque
	// token for it, which [AtLeast] takes. When a precondition does not hold
	// it applies nothing and returns an error matching
	// [ErrPreconditionFailed], which no other failure matches.
	Write(ctx context.Context, write Write) (string, error)

	// Clear removes every relationship that names object, as its resource or
	// as its subject, with or without a relation, through every resource type
	// and relation, and no other relationship. It clears however many there
	// are, whatever Limits.MaxUpdates is, and succeeds when there are none. It
	// returns a token at least as fresh as every removal, which [AtLeast]
	// takes. It need not be atomic: after an error, any of them may be gone,
	// and a repeat removes the rest.
	Clear(ctx context.Context, object Resource) (string, error)

	// Limits states the provider's bounds.
	Limits() Limits
}
