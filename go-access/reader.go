package access

import "context"

// Reader is the read interface a provider implements over its access
// engine. Callers reach it through an [Authority], which refuses a malformed
// read before the Reader sees it.
type Reader interface {
	// Evaluate decides one evaluation.
	Evaluate(ctx context.Context, freshness Freshness, evaluation Evaluation) (bool, error)

	// Evaluations decides every evaluation, one decision each, in their
	// order.
	Evaluations(ctx context.Context, freshness Freshness, evaluations []Evaluation) ([]bool, error)

	// Search returns one page of the search. The search's Token, when not
	// empty, is one the provider returned; the Page's Token is the
	// provider's own, empty after the last page.
	Search(ctx context.Context, freshness Freshness, search Search) (Page, error)

	// Limits states the provider's bounds.
	Limits() Limits
}
