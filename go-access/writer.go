package access

import "context"

// Writer is the write interface a provider implements over its access
// engine, apart from [Reader] so a consumer can depend on either alone.
// Callers reach it through a [Relationships], which refuses a malformed
// write before the Writer sees it.
type Writer interface {
	// Write applies the write atomically and returns the provider's opaque
	// token for it, which [AtLeast] takes.
	Write(ctx context.Context, write Write) (string, error)

	// Limits states the provider's bounds.
	Limits() Limits
}
