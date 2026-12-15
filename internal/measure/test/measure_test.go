package measure_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JaimeStill/spike-spicedb/internal/measure"
)

func millis(ns ...int) []time.Duration {
	ds := make([]time.Duration, len(ns))
	for i, n := range ns {
		ds[i] = time.Duration(n) * time.Millisecond
	}
	return ds
}

func TestSummarizeTakesPercentilesByNearestRank(t *testing.T) {
	twenty := millis(20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1)
	var hundred []int
	for n := 100; n >= 1; n-- {
		hundred = append(hundred, n)
	}
	for _, c := range []struct {
		name    string
		samples []time.Duration
		want    measure.Summary
	}{
		{"none", nil, measure.Summary{}},
		{"one", millis(7), measure.Summary{P50: 7 * time.Millisecond, P95: 7 * time.Millisecond, Max: 7 * time.Millisecond}},
		{"two", millis(9, 3), measure.Summary{P50: 3 * time.Millisecond, P95: 9 * time.Millisecond, Max: 9 * time.Millisecond}},
		{"twenty", twenty, measure.Summary{P50: 10 * time.Millisecond, P95: 19 * time.Millisecond, Max: 20 * time.Millisecond}},
		{"a hundred", millis(hundred...), measure.Summary{P50: 50 * time.Millisecond, P95: 95 * time.Millisecond, Max: 100 * time.Millisecond}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := measure.Summarize(c.samples); got != c.want {
				t.Errorf("Summarize: %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestSummarizeLeavesTheSamplesInOrder(t *testing.T) {
	samples := millis(3, 1, 2)
	measure.Summarize(samples)
	if want := millis(3, 1, 2); !slices.Equal(samples, want) {
		t.Errorf("samples after Summarize: %v, want %v", samples, want)
	}
}

func TestWriteTableWritesMarkdown(t *testing.T) {
	var b strings.Builder
	err := measure.WriteTable(&b, []measure.Row{
		{
			Reader: "1 grant", Measure: "LookupResources granted", Subject: "directory and file",
			Result: "1: 0 directories, 1 file",
			Timing: measure.Summary{P50: 1500 * time.Microsecond, P95: 2 * time.Millisecond, Max: 12345 * time.Microsecond},
		},
		{Reader: "1 grant", Measure: "directory page", Skipped: true},
		{Reader: "the root's viewer", Measure: "shared with me", Timing: measure.Summary{P50: 40 * time.Microsecond}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"| Reader | Measure | Subject | Result | p50 ms | p95 ms | max ms |",
		"|---|---|---|---|--:|--:|--:|",
		"| 1 grant | LookupResources granted | directory and file | 1: 0 directories, 1 file | 1.5 | 2.0 | 12.3 |",
		"| 1 grant | directory page | — | — | — | — | — |",
		"| the root's viewer | shared with me | — | — | 0.0 | 0.0 | 0.0 |",
	}, "\n") + "\n"
	if got := b.String(); got != want {
		t.Errorf("WriteTable:\n%s\nwant\n%s", got, want)
	}
}

func TestWriteTableWritesTheHeaderAlone(t *testing.T) {
	var b strings.Builder
	if err := measure.WriteTable(&b, nil); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(b.String(), "\n"); lines != 2 {
		t.Errorf("WriteTable of no rows: %d lines, want the header's 2:\n%s", lines, b.String())
	}
}
