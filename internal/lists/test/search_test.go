package lists_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"slices"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const otherCallerID = "01a2b3c4-0000-4000-8000-000000000002"

func boundPattern(t *testing.T, db *session) string {
	t.Helper()
	if len(db.args) != 1 {
		t.Fatalf("%d statements with arguments, want one", len(db.args))
	}
	var patterns []string
	for _, arg := range db.args[0] {
		if s, ok := arg.(string); ok {
			patterns = append(patterns, s)
		}
	}
	if len(patterns) == 0 || slices.ContainsFunc(patterns, func(p string) bool { return p != patterns[0] }) {
		t.Fatalf("the statement's text arguments are %q, want one pattern", patterns)
	}
	return patterns[0]
}

func TestSearchEscapesTheTermLiterally(t *testing.T) {
	for _, tc := range []struct {
		term, pattern string
	}{
		{"", `%%`},
		{"Report", `%Report%`},
		{"50%", `%50\%%`},
		{"a_b", `%a\_b%`},
		{`back\slash`, `%back\\slash%`},
		{`%_\`, `%\%\_\\%`},
		{`\%`, `%\\\%%`},
	} {
		t.Run(tc.term, func(t *testing.T) {
			s, db := newService(t, &authority{granted: map[string][]string{}})
			_, err := s.Search(t.Context(), callerID, tc.term, lists.Page{}, lists.ListOptions{})
			if !errors.Is(err, errUnreachable) {
				t.Fatalf("Search: %v, want the database's error", err)
			}
			if got := boundPattern(t, db); got != tc.pattern {
				t.Errorf("bound %q, want %q", got, tc.pattern)
			}
		})
	}
}

type lookedUp struct {
	permission, resourceType string
	limit                    int
}

func asked(a *authority) []lookedUp {
	got := make([]lookedUp, len(a.lookups))
	for i, l := range a.lookups {
		got[i] = lookedUp{l.search.Action.Name, l.search.ResourceType, l.search.Limit}
	}
	return got
}

func TestSearchLooksUpGrantedThenOwned(t *testing.T) {
	written := access.AtLeast("written")
	a := &authority{granted: map[string][]string{"directory": {"d1"}, "file": {"f1"}}, owned: []string{"d1"}}
	s, _ := newService(t, a)
	_, _ = s.Search(t.Context(), callerID, "x", lists.Page{}, lists.ListOptions{Freshness: written})
	want := []lookedUp{
		{"granted", "directory", searchLimit},
		{"granted", "file", searchLimit},
		{"owned", "directory", searchLimit},
	}
	if got := asked(a); !slices.Equal(got, want) {
		t.Errorf("lookups %v, want %v", got, want)
	}
	for _, l := range a.lookups {
		if l.freshness != written {
			t.Errorf("the %s lookup carried %v, want %v", l.search.Action.Name, l.freshness, written)
		}
		if l.search.Subject != (access.Subject{Type: "user", ID: callerID}) {
			t.Errorf("looked up for %v, want the user %s", l.search.Subject, callerID)
		}
	}
}

func TestSearchCountsOwnedApartAgainstTheSameCap(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		directories, files, owned int
		refused                   bool
		lookups                   int
	}{
		{"grants at the cap and owned at the cap", 3, 2, 5, false, 3},
		{"grants at the cap and owned one past it", 3, 2, 6, true, 3},
		{"grants one past the cap", 3, 3, 0, true, 2},
		{"no grants and owned one past the cap", 0, 0, 6, true, 3},
		{"directories alone at the cap and owned at the cap", 5, 0, 5, false, 3},
		{"directories at the cap with one file", 5, 1, 0, true, 2},
		{"directories alone one below the cap and owned one below it", 4, 0, 4, false, 3},
		{"directories alone one past the cap", 6, 0, 0, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &authority{
				granted: map[string][]string{"directory": ids("d", tc.directories), "file": ids("f", tc.files)},
				owned:   ids("o", tc.owned),
			}
			s, db := newService(t, a)
			_, err := s.Search(t.Context(), callerID, "x", lists.Page{}, lists.ListOptions{MaxGrants: 5})
			if tc.refused {
				if !errors.Is(err, lists.ErrTooManyGrants) {
					t.Errorf("Search: %v, want ErrTooManyGrants", err)
				}
				if db.calls != 0 {
					t.Errorf("a refused search ran %d statements, want none", db.calls)
				}
			} else if !errors.Is(err, errUnreachable) {
				t.Errorf("Search: %v, want the database's error", err)
			}
			if len(a.lookups) != tc.lookups {
				t.Fatalf("lookups %v, want %d", asked(a), tc.lookups)
			}
			if tc.lookups == 3 && a.lookups[2].search.Action.Name != "owned" {
				t.Errorf("the third lookup is %s, want owned", a.lookups[2].search.Action.Name)
			}
			for i, l := range a.lookups {
				if l.search.Limit != searchLimit {
					t.Errorf("lookup %d: a limit of %d, want %d, whatever the count", i+1, l.search.Limit, searchLimit)
				}
			}
		})
	}
}

func TestSearchRefusesInOrder(t *testing.T) {
	failure := errors.New("SpiceDB is unavailable")
	for _, tc := range []struct {
		name    string
		page    lists.Page
		a       *authority
		want    error
		lookups int
	}{
		{"a cursor not issued, before any lookup", lists.Page{After: "!!!"}, &authority{}, lists.ErrCursor, 0},
		{"a size out of range, before any lookup", lists.Page{Size: lists.MaxPageSize + 1}, &authority{}, lists.ErrPageSize, 0},
		{"a failed granted lookup, before owned", lists.Page{}, &authority{err: failure}, failure, 1},
		{"too many grants, before owned", lists.Page{}, &authority{granted: map[string][]string{"directory": ids("d", 2)}}, lists.ErrTooManyGrants, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newService(t, tc.a)
			_, err := s.Search(t.Context(), callerID, "x", tc.page, lists.ListOptions{MaxGrants: 1})
			if !errors.Is(err, tc.want) {
				t.Errorf("Search: %v, want %v", err, tc.want)
			}
			if len(tc.a.lookups) != tc.lookups || db.calls != 0 {
				t.Errorf("lookups %v and %d statements, want %d lookups and none", asked(tc.a), db.calls, tc.lookups)
			}
		})
	}
}

type pageDB struct {
	rows    [][]driver.Value
	queries int
}

func (d *pageDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *pageDB) Driver() driver.Driver                        { return d }
func (d *pageDB) Open(string) (driver.Conn, error)             { return d, nil }
func (d *pageDB) Prepare(string) (driver.Stmt, error)          { return d, nil }
func (d *pageDB) Close() error                                 { return nil }
func (d *pageDB) Begin() (driver.Tx, error)                    { return nil, errUnreachable }
func (d *pageDB) NumInput() int                                { return -1 }
func (d *pageDB) CheckNamedValue(*driver.NamedValue) error     { return nil }

func (d *pageDB) Exec([]driver.Value) (driver.Result, error) { return nil, errUnreachable }

func (d *pageDB) Query([]driver.Value) (driver.Rows, error) {
	d.queries++
	return &pageRows{values: d.rows}, nil
}

type pageRows struct {
	values [][]driver.Value
	next   int
}

func (r *pageRows) Columns() []string {
	return []string{"id", "name", "kind", "name_only", "sqlate_row", "sqlate_total"}
}

func (r *pageRows) Close() error { return nil }

func (r *pageRows) Next(dest []driver.Value) error {
	if r.next == len(r.values) {
		return io.EOF
	}
	copy(dest, r.values[r.next])
	r.next++
	return nil
}

func TestASearchCursorContinuesOnlyItsCallerAndTerm(t *testing.T) {
	pages := &pageDB{rows: [][]driver.Value{
		{"01a2b3c4-0000-4000-8000-0000000000a1", "alpha", "file", false, int64(1), int64(2)},
		{"01a2b3c4-0000-4000-8000-0000000000a2", "alpine", "file", false, int64(1), int64(2)},
	}}
	db := sql.OpenDB(pages)
	t.Cleanup(func() { _ = db.Close() })
	a := &authority{granted: map[string][]string{}}
	s, err := lists.New(db, access.New(a))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	first, err := s.Search(t.Context(), callerID, "alp", lists.Page{Size: 1}, lists.ListOptions{})
	if err != nil || first.Next == "" || first.Total != 2 {
		t.Fatalf("the first page: next %q, total %d, %v; want a cursor and a total of 2", first.Next, first.Total, err)
	}
	for _, tc := range []struct {
		name string
		list func() error
	}{
		{"another term", func() error {
			_, err := s.Search(t.Context(), callerID, "alpha", lists.Page{After: first.Next}, lists.ListOptions{})
			return err
		}},
		{"the term in another case", func() error {
			_, err := s.Search(t.Context(), callerID, "ALP", lists.Page{After: first.Next}, lists.ListOptions{})
			return err
		}},
		{"another caller", func() error {
			_, err := s.Search(t.Context(), otherCallerID, "alp", lists.Page{After: first.Next}, lists.ListOptions{})
			return err
		}},
		{"what is shared with the caller", func() error {
			_, err := s.SharedWithMe(t.Context(), callerID, lists.Page{After: first.Next}, lists.ListOptions{})
			return err
		}},
		{"a directory page", func() error {
			_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{After: first.Next}, lists.ListOptions{})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.lookups, a.checks = nil, nil
			queries := pages.queries
			if err := tc.list(); !errors.Is(err, lists.ErrCursor) {
				t.Errorf("%v, want ErrCursor", err)
			}
			if len(a.lookups)+len(a.checks) != 0 || pages.queries != queries {
				t.Errorf("a refused cursor made %d lookups and %d checks and ran %d statements, want none", len(a.lookups), len(a.checks), pages.queries-queries)
			}
		})
	}
	t.Run("the same caller and term", func(t *testing.T) {
		pages.rows = pages.rows[1:]
		next, err := s.Search(t.Context(), callerID, "alp", lists.Page{Size: 1, After: first.Next}, lists.ListOptions{})
		if err != nil {
			t.Fatalf("the second page: %v", err)
		}
		if len(next.Entries) != 1 || next.Entries[0].Name != "alpine" || next.Next != "" {
			t.Errorf("the second page: %v, next %q; want alpine alone and no cursor", next.Entries, next.Next)
		}
	})
}
