package access

import "errors"

// Each sentinel names one read an [Authority] refuses before any provider
// call. A refusal wraps its sentinel with the detail, so errors.Is matches
// it.
var (
	// ErrNoEvaluations refuses an Evaluations call with no evaluations.
	ErrNoEvaluations = errors.New("access: no evaluations")

	// ErrLimit refuses a search whose limit is outside 1 to the provider's
	// Limits.MaxSearch.
	ErrLimit = errors.New("access: search limit out of range")

	// ErrTokenMismatch refuses a search continued under a different subject,
	// action, resource type, limit, or freshness than its first page used.
	ErrTokenMismatch = errors.New("access: search token from a different search")

	// ErrInvalidToken refuses a search continued with a token no
	// [Authority] issued.
	ErrInvalidToken = errors.New("access: invalid search token")
)
