package measure

import (
	"io"
	"strconv"
	"strings"
	"time"
)

// Row is one line of the results table: the Reader measured, the Measure
// taken, its Subject, such as the directory listed, and Result, the result
// sizes it recorded. A Skipped row has no timing, such as a directory page
// for a reader that can open no directory.
type Row struct {
	Reader  string
	Measure string
	Subject string
	Result  string
	Timing  Summary
	Skipped bool
}

// WriteTable writes rows as a Markdown table, each timing in milliseconds
// to one decimal place, and an em dash for an empty Subject or Result and
// for each timing of a Skipped row.
func WriteTable(w io.Writer, rows []Row) error {
	lines := []string{
		"| Reader | Measure | Subject | Result | p50 ms | p95 ms | max ms |",
		"|---|---|---|---|--:|--:|--:|",
	}
	for _, r := range rows {
		timings := []string{dash, dash, dash}
		if !r.Skipped {
			timings = []string{millis(r.Timing.P50), millis(r.Timing.P95), millis(r.Timing.Max)}
		}
		cells := append([]string{r.Reader, r.Measure, orDash(r.Subject), orDash(r.Result)}, timings...)
		lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
	}
	_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

const dash = "—"

func orDash(s string) string {
	if s == "" {
		return dash
	}
	return s
}

func millis(d time.Duration) string {
	return strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 1, 64)
}

func count(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return "-" + count(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return count(n) + " " + many
}
