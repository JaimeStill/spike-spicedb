// Package measure is the composition root of the measure program:
//
//   - Run opens PostgreSQL's connection pool, of at most 32 open and 32 idle
//     connections, the tree over it, and the access authority in SpiceDB,
//     writes the schema, loads the dataset of Seed with dataset's default
//     Options, measures every reader, writes the results table and the
//     verdict, closes both, and returns the process's exit code.
//   - Seed is the dataset's seed, Runs how many timed runs each measure
//     takes, and Term the search term timed.
//   - Summarize gives a measure's Summary, its p50, p95, and max, and
//     WriteTable writes each Row of results as a Markdown table.
//   - Compare walks a list page by page and compares it with the entries
//     wanted, and Compared is what it found: the pages, the entries, and
//     the first mismatch.
//
// Each named reader and the root's viewer is measured in turn: one warm-up
// run of every measure, not counted, then Runs runs of each, every one
// under minimize_latency, as lists run in use. The measures are SpiceDB's
// lookup of granted and of view, each on directories and files, whole,
// followed in pages of the authority's Limits.MaxSearch; the first page, of
// the default size, of a directory, of what is shared with the reader, and
// of its search for Term. The directory is the root for the root's viewer
// and, for each other reader, the directory it may open with the most
// children, the first by path among equals; a reader that can open none
// has no directory page. Every run must give the warm-up's result sizes.
//
// Before measuring, Run waits until minimize_latency sees the load, then
// checks the verdict at least as fresh as the load, untimed: the granted
// lookup of the reader with the most grants returns every one without
// error, and every list of every reader equals SpiceDB's bulk checks of
// granted and open on every item and of manage on every restricted
// directory, each list walked with Compare. What is shared with the reader
// is the items that check granted. Its search for the empty term is the
// items that check open and, by name only, the restricted directories that
// check manage and not open. Each directory's page is its children that do
// the same, and a directory that checks no on open is refused with
// lists.ErrNotFound. Each is ordered by name, then kind, then id. The
// verdict fails when any of these does not hold, and nothing else fails
// it; the timings never do.
package measure
