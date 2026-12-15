package lists_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"

	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const (
	callerID    = "01a2b3c4-0000-4000-8000-000000000001"
	directoryID = "01a2b3c4-0000-4000-8000-0000000000d1"
)

var errUnreachable = errors.New("the database is unreachable")

type session struct{ calls int }

func (s *session) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	s.calls++
	return nil, errUnreachable
}

func (s *session) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	s.calls++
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

type authority struct {
	open   bool
	err    error
	checks []check
	bulk   int
}

func (a *authority) Allowed(_ context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) (bool, error) {
	a.checks = append(a.checks, check{freshness, subject, permission, resource})
	return a.open, a.err
}

func (a *authority) AllowedAmong(_ context.Context, _ *v1.ZedToken, items []*v1.CheckBulkPermissionsRequestItem) ([]bool, error) {
	a.bulk++
	return make([]bool, len(items)), nil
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
