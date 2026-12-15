package measure

import (
	"slices"
	"time"
)

// Summary is the p50, p95, and max of one measure's timed runs.
type Summary struct {
	P50, P95, Max time.Duration
}

// Summarize returns the Summary of samples, each percentile by nearest
// rank: the smallest sample at least that share of the samples are at or
// below. It leaves samples in their order, and returns the zero Summary
// when there are none.
func Summarize(samples []time.Duration) Summary {
	if len(samples) == 0 {
		return Summary{}
	}
	sorted := slices.Sorted(slices.Values(samples))
	return Summary{P50: rank(sorted, 50), P95: rank(sorted, 95), Max: sorted[len(sorted)-1]}
}

func rank(sorted []time.Duration, percent int) time.Duration {
	n := (percent*len(sorted) + 99) / 100
	return sorted[max(n, 1)-1]
}
