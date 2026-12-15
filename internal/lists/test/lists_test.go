package lists_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const (
	callerID    = "01a2b3c4-0000-4000-8000-000000000001"
	directoryID = "01a2b3c4-0000-4000-8000-0000000000d1"
	searchLimit = 1_000
)

var errUnreachable = errors.New("the database is unreachable")

type session struct {
	calls int
	args  [][]any
}

func (s *session) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	s.calls++
	return nil, errUnreachable
}

func (s *session) QueryContext(_ context.Context, _ string, args ...any) (*sql.Rows, error) {
	s.calls++
	s.args = append(s.args, args)
	return nil, errUnreachable
}

func (s *session) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	s.calls++
	return nil, errUnreachable
}

type check struct {
	freshness  access.Freshness
	evaluation access.Evaluation
}

type lookup struct {
	freshness access.Freshness
	search    access.Search
}

type authority struct {
	open    bool
	err     error
	checks  []check
	bulk    int
	granted map[string][]string
	owned   []string
	lookups []lookup
}

func (a *authority) Limits() access.Limits {
	return access.Limits{MaxSearch: searchLimit}
}

func (a *authority) Evaluate(_ context.Context, freshness access.Freshness, evaluation access.Evaluation) (bool, error) {
	a.checks = append(a.checks, check{freshness, evaluation})
	return a.open, a.err
}

func (a *authority) Evaluations(_ context.Context, _ access.Freshness, evaluations []access.Evaluation) ([]bool, error) {
	a.bulk++
	return make([]bool, len(evaluations)), nil
}

func (a *authority) Search(_ context.Context, freshness access.Freshness, search access.Search) (access.Page, error) {
	a.lookups = append(a.lookups, lookup{freshness, search})
	if a.err != nil {
		return access.Page{}, a.err
	}
	start := 0
	if search.Token != "" {
		at, limit, _ := strings.Cut(search.Token, "@")
		if limit != strconv.Itoa(search.Limit) {
			return access.Page{}, fmt.Errorf("a cursor issued at a limit of %s, continued at %d", limit, search.Limit)
		}
		start, _ = strconv.Atoi(at)
	}
	all := a.granted[search.ResourceType]
	if search.Action.Name == "owned" {
		all = a.owned
	}
	end := min(start+search.Limit, len(all))
	page := access.Page{IDs: all[start:end]}
	if end-start == search.Limit {
		page.Token = fmt.Sprintf("%d@%d", end, search.Limit)
	}
	return page, nil
}

func newService(t *testing.T, a *authority) (*lists.Service, *session) {
	t.Helper()
	db := &session{}
	s, err := lists.New(db, access.New(a))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, db
}

func TestARefusedDirectoryIsNotFound(t *testing.T) {
	a := &authority{}
	s, db := newService(t, a)
	_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{}, lists.ListOptions{})
	if !errors.Is(err, lists.ErrNotFound) {
		t.Fatalf("DirectoryPage: %v, want ErrNotFound", err)
	}
	if len(a.checks) != 1 || a.bulk != 0 {
		t.Fatalf("%d checks and %d bulk checks, want 1 and 0", len(a.checks), a.bulk)
	}
	e := a.checks[0].evaluation
	if e.Action.Name != "open" || e.Resource.Type != "directory" || e.Resource.ID != directoryID {
		t.Errorf("checked %s on %s:%s, want open on directory:%s", e.Action.Name, e.Resource.Type, e.Resource.ID, directoryID)
	}
	if e.Subject != (access.Subject{Type: "user", ID: callerID}) {
		t.Errorf("checked for %v, want the user %s", e.Subject, callerID)
	}
	if db.calls != 0 {
		t.Errorf("a refused page ran %d statements, want none", db.calls)
	}
}

func TestAFailedCheckIsNoRefusal(t *testing.T) {
	failure := errors.New("SpiceDB is unavailable")
	s, _ := newService(t, &authority{err: failure})
	_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{}, lists.ListOptions{})
	if !errors.Is(err, failure) || !errors.Is(err, lists.ErrUnanswered) || errors.Is(err, lists.ErrNotFound) {
		t.Errorf("DirectoryPage: %v, want ErrUnanswered with the check's error, and not ErrNotFound", err)
	}
}

func TestACheckedPageAsksNothingAboutItsDirectory(t *testing.T) {
	a := &authority{}
	s, db := newService(t, a)
	_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{}, lists.ListOptions{SkipOpenCheck: true})
	if !errors.Is(err, errUnreachable) || errors.Is(err, lists.ErrUnanswered) {
		t.Errorf("DirectoryPage: %v, want the database's error alone", err)
	}
	if len(a.checks) != 0 || db.calls != 1 {
		t.Errorf("%d checks and %d statements, want 0 and 1", len(a.checks), db.calls)
	}
}

func TestTheZeroOptionsMinimizeLatency(t *testing.T) {
	a := &authority{}
	s, _ := newService(t, a)
	written := access.AtLeast("written")
	for _, opts := range []lists.ListOptions{{}, {Freshness: written}} {
		_, _ = s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{}, opts)
	}
	if len(a.checks) != 2 {
		t.Fatalf("%d checks, want 2", len(a.checks))
	}
	if a.checks[0].freshness != (access.Freshness{}) {
		t.Errorf("the zero options carried %v, want access.Fastest", a.checks[0].freshness)
	}
	if a.checks[1].freshness != written {
		t.Errorf("the options' freshness arrived as %v, want %v", a.checks[1].freshness, written)
	}
}

func TestACursorNotIssuedIsRefused(t *testing.T) {
	for name, cursor := range map[string]lists.Cursor{
		"not base64":      "!!!",
		"not a cursor":    lists.Cursor(base64.RawURLEncoding.EncodeToString([]byte("page 2"))),
		"an empty object": lists.Cursor(base64.RawURLEncoding.EncodeToString([]byte("{}"))),
	} {
		t.Run(name, func(t *testing.T) {
			a := &authority{open: true}
			s, db := newService(t, a)
			_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{After: cursor}, lists.ListOptions{})
			if !errors.Is(err, lists.ErrCursor) {
				t.Errorf("DirectoryPage: %v, want ErrCursor", err)
			}
			if len(a.checks) != 0 || db.calls != 0 {
				t.Errorf("a refused cursor made %d checks and ran %d statements, want none", len(a.checks), db.calls)
			}
		})
	}
}

func TestAPageSizeOutOfRangeIsRefused(t *testing.T) {
	for _, size := range []int{-1, lists.MaxPageSize + 1} {
		a := &authority{open: true}
		s, _ := newService(t, a)
		_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{Size: size}, lists.ListOptions{})
		if !errors.Is(err, lists.ErrPageSize) {
			t.Errorf("size %d: %v, want ErrPageSize", size, err)
		}
		if len(a.checks) != 0 {
			t.Errorf("size %d: %d checks, want none", size, len(a.checks))
		}
	}
}

func TestAnAllowedPageReadsTheTree(t *testing.T) {
	s, db := newService(t, &authority{open: true})
	for _, size := range []int{0, 1, lists.MaxPageSize} {
		_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{Size: size}, lists.ListOptions{})
		if !errors.Is(err, errUnreachable) {
			t.Errorf("size %d: %v, want the database's error", size, err)
		}
	}
	if db.calls == 0 {
		t.Error("an allowed page ran no statement")
	}
}

func TestNewRequiresItsInputs(t *testing.T) {
	for name, build := range map[string]func(){
		"lists: New requires a DB":         func() { _, _ = lists.New(nil, access.New(&authority{})) },
		"lists: New requires an Authority": func() { _, _ = lists.New(&session{}, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != name {
					t.Errorf("panic %v, want %q", got, name)
				}
			}()
			build()
		})
	}
}

func ids(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s-%05d", prefix, i)
	}
	return out
}

func boundIDs(t *testing.T, db *session) (directories, files []string) {
	t.Helper()
	if len(db.args) != 1 || len(db.args[0]) < 2 {
		t.Fatalf("%d statements with arguments %v, want one bound to the two id arrays", len(db.args), db.args)
	}
	directories, okD := db.args[0][0].([]string)
	files, okF := db.args[0][1].([]string)
	if !okD || !okF {
		t.Fatalf("the statement's first arguments are %T and %T, want two []string", db.args[0][0], db.args[0][1])
	}
	return directories, files
}

func TestSharedWithMeFollowsEachLookupsCursor(t *testing.T) {
	directories, files := ids("d", 2*searchLimit+500), ids("f", 10)
	a := &authority{granted: map[string][]string{"directory": directories, "file": files}}
	s, db := newService(t, a)
	_, err := s.SharedWithMe(t.Context(), callerID, lists.Page{}, lists.ListOptions{})
	if !errors.Is(err, errUnreachable) {
		t.Fatalf("SharedWithMe: %v, want the database's error", err)
	}
	type asked struct {
		resourceType string
		limit        int
		after        string
	}
	var got []asked
	for _, l := range a.lookups {
		if l.search.Action.Name != "granted" {
			t.Errorf("looked up %s, want granted", l.search.Action.Name)
		}
		if l.search.Subject != (access.Subject{Type: "user", ID: callerID}) {
			t.Errorf("looked up for %v, want the user %s", l.search.Subject, callerID)
		}
		got = append(got, asked{l.search.ResourceType, l.search.Limit, l.search.Token})
	}
	want := []asked{
		{"directory", searchLimit, ""},
		{"directory", searchLimit, "1000@1000"},
		{"directory", searchLimit, "2000@1000"},
		{"file", searchLimit, ""},
	}
	if !slices.Equal(got, want) {
		t.Errorf("lookups %v, want %v", got, want)
	}
	boundD, boundF := boundIDs(t, db)
	if !slices.Equal(boundD, directories) || !slices.Equal(boundF, files) {
		t.Errorf("bound %d directories and %d files, want %d and %d", len(boundD), len(boundF), len(directories), len(files))
	}
}

func TestSharedWithMeRefusesPastTheCap(t *testing.T) {
	for _, tc := range []struct {
		name        string
		directories int
		files       int
		max         int
		refused     bool
		lookups     int
	}{
		{"one below the cap", 3, 1, 5, false, 2},
		{"at the cap", 3, 2, 5, false, 2},
		{"one past the cap", 3, 3, 5, true, 2},
		{"past the cap in directories alone", 7, 0, 5, true, 1},
		{"one below the cap in directories alone", 4, 0, 5, false, 2},
		{"one below the cap in directories, filled by one file", 4, 1, 5, false, 2},
		{"at the cap in directories alone", 5, 0, 5, false, 2},
		{"at the cap in directories, with one file", 5, 1, 5, true, 2},
		{"at the cap in directories, with files past one batch", 5, 1_500, 5, true, 2},
		{"one past the cap in directories alone", 6, 0, 5, true, 1},
		{"at the cap, over three batches", 2_400, 100, 2_500, false, 4},
		{"past the cap within a batch's cursor", 2_400, 0, 1_500, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &authority{granted: map[string][]string{"directory": ids("d", tc.directories), "file": ids("f", tc.files)}}
			s, db := newService(t, a)
			_, err := s.SharedWithMe(t.Context(), callerID, lists.Page{}, lists.ListOptions{MaxGrants: tc.max})
			if tc.refused {
				if !errors.Is(err, lists.ErrTooManyGrants) {
					t.Errorf("SharedWithMe: %v, want ErrTooManyGrants", err)
				}
				if db.calls != 0 {
					t.Errorf("a refused list ran %d statements, want none", db.calls)
				}
			} else if !errors.Is(err, errUnreachable) {
				t.Errorf("SharedWithMe: %v, want the database's error", err)
			}
			if len(a.lookups) != tc.lookups {
				t.Errorf("%d lookups, want %d", len(a.lookups), tc.lookups)
			}
			for i, l := range a.lookups {
				if l.search.Limit != searchLimit {
					t.Errorf("lookup %d: a limit of %d, want %d, whatever the count", i+1, l.search.Limit, searchLimit)
				}
			}
		})
	}
}

func TestSharedWithMeDefaultsItsCap(t *testing.T) {
	for _, maxGrants := range []int{0, -1} {
		for _, tc := range []struct {
			grants  int
			refused bool
		}{
			{lists.DefaultMaxGrants, false},
			{lists.DefaultMaxGrants + 1, true},
		} {
			a := &authority{granted: map[string][]string{"directory": ids("d", tc.grants)}}
			s, _ := newService(t, a)
			_, err := s.SharedWithMe(t.Context(), callerID, lists.Page{}, lists.ListOptions{MaxGrants: maxGrants})
			if refused := errors.Is(err, lists.ErrTooManyGrants); refused != tc.refused {
				t.Errorf("MaxGrants %d, %d grants: %v, want refused %t", maxGrants, tc.grants, err, tc.refused)
			}
		}
	}
}

func TestSharedWithMeCountsEachItemOnce(t *testing.T) {
	directories := []string{"d1", "d2", "d1", "d3", "d2"}
	a := &authority{granted: map[string][]string{"directory": directories, "file": {"f1", "f1"}}}
	s, db := newService(t, a)
	_, err := s.SharedWithMe(t.Context(), callerID, lists.Page{}, lists.ListOptions{MaxGrants: 4})
	if !errors.Is(err, errUnreachable) {
		t.Fatalf("SharedWithMe: %v, want the database's error, four items within the cap of 4", err)
	}
	boundD, boundF := boundIDs(t, db)
	if !slices.Equal(boundD, []string{"d1", "d2", "d3"}) || !slices.Equal(boundF, []string{"f1"}) {
		t.Errorf("bound directories %v and files %v, want [d1 d2 d3] and [f1]", boundD, boundF)
	}
}

func TestSharedWithMeBindsEmptyArraysForNoGrants(t *testing.T) {
	s, db := newService(t, &authority{granted: map[string][]string{}})
	_, _ = s.SharedWithMe(t.Context(), callerID, lists.Page{}, lists.ListOptions{})
	boundD, boundF := boundIDs(t, db)
	if boundD == nil || boundF == nil || len(boundD)+len(boundF) != 0 {
		t.Errorf("bound %#v and %#v, want two empty arrays", boundD, boundF)
	}
}

func TestSharedWithMePassesItsFreshness(t *testing.T) {
	written := access.AtLeast("written")
	for _, opts := range []lists.ListOptions{{}, {Freshness: written}} {
		a := &authority{granted: map[string][]string{}}
		s, _ := newService(t, a)
		_, _ = s.SharedWithMe(t.Context(), callerID, lists.Page{}, opts)
		if len(a.lookups) != 2 {
			t.Fatalf("%d lookups, want 2", len(a.lookups))
		}
		for _, l := range a.lookups {
			if l.freshness != opts.Freshness {
				t.Errorf("a lookup carried %v, want %v", l.freshness, opts.Freshness)
			}
		}
	}
}

func TestSharedWithMeFailsWithItsLookup(t *testing.T) {
	failure := errors.New("SpiceDB is unavailable")
	s, db := newService(t, &authority{err: failure})
	_, err := s.SharedWithMe(t.Context(), callerID, lists.Page{}, lists.ListOptions{})
	if !errors.Is(err, failure) {
		t.Errorf("SharedWithMe: %v, want the lookup's error", err)
	}
	if db.calls != 0 {
		t.Errorf("a failed lookup ran %d statements, want none", db.calls)
	}
}

func TestSharedWithMeRefusesBadPagesBeforeLookingUp(t *testing.T) {
	for _, tc := range []struct {
		name string
		page lists.Page
		want error
	}{
		{"a cursor not issued", lists.Page{After: "!!!"}, lists.ErrCursor},
		{"a negative size", lists.Page{Size: -1}, lists.ErrPageSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &authority{}
			s, _ := newService(t, a)
			_, err := s.SharedWithMe(t.Context(), callerID, tc.page, lists.ListOptions{})
			if !errors.Is(err, tc.want) {
				t.Errorf("SharedWithMe: %v, want %v", err, tc.want)
			}
			if len(a.lookups) != 0 {
				t.Errorf("%d lookups, want none", len(a.lookups))
			}
		})
	}
}
