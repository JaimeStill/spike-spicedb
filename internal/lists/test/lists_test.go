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

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"

	"github.com/JaimeStill/spike-spicedb/internal/access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const (
	callerID    = "01a2b3c4-0000-4000-8000-000000000001"
	directoryID = "01a2b3c4-0000-4000-8000-0000000000d1"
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
	freshness  *v1.ZedToken
	subject    *v1.SubjectReference
	permission string
	resource   *v1.ObjectReference
}

type lookup struct {
	freshness    *v1.ZedToken
	subject      *v1.SubjectReference
	permission   string
	resourceType string
	page         access.LookupPage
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

func (a *authority) Allowed(_ context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) (bool, error) {
	a.checks = append(a.checks, check{freshness, subject, permission, resource})
	return a.open, a.err
}

func (a *authority) AllowedAmong(_ context.Context, _ *v1.ZedToken, items []*v1.CheckBulkPermissionsRequestItem) ([]bool, error) {
	a.bulk++
	return make([]bool, len(items)), nil
}

func (a *authority) Lookup(_ context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission, resourceType string, page access.LookupPage) (access.Found, error) {
	a.lookups = append(a.lookups, lookup{freshness, subject, permission, resourceType, page})
	if a.err != nil {
		return access.Found{}, a.err
	}
	start := 0
	if page.After != nil {
		at, limit, _ := strings.Cut(page.After.Token, "@")
		if limit != strconv.Itoa(page.Limit) {
			return access.Found{}, fmt.Errorf("a cursor issued at a limit of %s, continued at %d", limit, page.Limit)
		}
		start, _ = strconv.Atoi(at)
	}
	all := a.granted[resourceType]
	if permission == "owned" {
		all = a.owned
	}
	end := min(start+page.Limit, len(all))
	found := access.Found{IDs: all[start:end]}
	if end-start == page.Limit {
		found.Next = &v1.Cursor{Token: fmt.Sprintf("%d@%d", end, page.Limit)}
	}
	return found, nil
}

func newService(t *testing.T, a *authority) (*lists.Service, *session) {
	t.Helper()
	db := &session{}
	s, err := lists.New(db, a)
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
	c := a.checks[0]
	if c.permission != "open" || c.resource.ObjectType != "directory" || c.resource.ObjectId != directoryID {
		t.Errorf("checked %s on %s:%s, want open on directory:%s", c.permission, c.resource.ObjectType, c.resource.ObjectId, directoryID)
	}
	if c.subject.Object.ObjectType != "user" || c.subject.Object.ObjectId != callerID || c.subject.OptionalRelation != "" {
		t.Errorf("checked for %v, want the user %s", c.subject, callerID)
	}
	if db.calls != 0 {
		t.Errorf("a refused page ran %d statements, want none", db.calls)
	}
}

func TestAFailedCheckIsNoRefusal(t *testing.T) {
	failure := errors.New("SpiceDB is unavailable")
	s, _ := newService(t, &authority{err: failure})
	_, err := s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{}, lists.ListOptions{})
	if !errors.Is(err, failure) || errors.Is(err, lists.ErrNotFound) {
		t.Errorf("DirectoryPage: %v, want the check's error and not ErrNotFound", err)
	}
}

func TestTheZeroOptionsMinimizeLatency(t *testing.T) {
	a := &authority{}
	s, _ := newService(t, a)
	token := &v1.ZedToken{Token: "written"}
	for _, opts := range []lists.ListOptions{{}, {Freshness: token}} {
		_, _ = s.DirectoryPage(t.Context(), callerID, directoryID, lists.Page{}, opts)
	}
	if len(a.checks) != 2 {
		t.Fatalf("%d checks, want 2", len(a.checks))
	}
	if a.checks[0].freshness != nil {
		t.Errorf("the zero options carried the token %v, want none", a.checks[0].freshness)
	}
	if a.checks[1].freshness != token {
		t.Errorf("the options' token arrived as %v, want %v", a.checks[1].freshness, token)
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
		"lists: New requires a DB":         func() { _, _ = lists.New(nil, &authority{}) },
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
	directories, files := ids("d", 2*access.LookupBatch+500), ids("f", 10)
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
		if l.permission != "granted" {
			t.Errorf("looked up %s, want granted", l.permission)
		}
		if l.subject.Object.ObjectType != "user" || l.subject.Object.ObjectId != callerID || l.subject.OptionalRelation != "" {
			t.Errorf("looked up for %v, want the user %s", l.subject, callerID)
		}
		after := ""
		if l.page.After != nil {
			after = l.page.After.Token
		}
		got = append(got, asked{l.resourceType, l.page.Limit, after})
	}
	want := []asked{
		{"directory", access.LookupBatch, ""},
		{"directory", access.LookupBatch, "1000@1000"},
		{"directory", access.LookupBatch, "2000@1000"},
		{"file", access.LookupBatch, ""},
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
				if l.page.Limit != access.LookupBatch {
					t.Errorf("lookup %d: a limit of %d, want %d, whatever the count", i+1, l.page.Limit, access.LookupBatch)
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
	token := &v1.ZedToken{Token: "written"}
	for _, opts := range []lists.ListOptions{{}, {Freshness: token}} {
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
