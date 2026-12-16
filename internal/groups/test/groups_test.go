package groups_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	"github.com/JaimeStill/spike-spicedb/internal/groups"
)

const groupID = "01a275db-9d2e-70a4-ac85-90dc5cc3327a"

func newService(t *testing.T, responses ...sqltest.Response) (*groups.Service, *sqlate.DB, *sqltest.Recorder) {
	t.Helper()
	pool, recorder := sqltest.Open(t, responses...)
	db := sqlate.Wrap(pool, sqltest.Dialect{})
	s, err := groups.New(db)
	if err != nil {
		t.Fatal(err)
	}
	return s, db, recorder
}

func TestANameIsOneThatPeopleCanTellApart(t *testing.T) {
	for name, want := range map[string]string{
		"staff":                        "",
		"R&D / Platform (EMEA)":        "",
		"Équipe":                       "",
		strings.Repeat("é", 255):       "",
		strings.Repeat("e\u0301", 255): "",
		strings.Repeat("é", 256):       "at most 255 characters",
		"":                             "empty",
		" ":                            "white space",
		"staff ":                       "white space",
		"\u00a0staff":                  "white space",
		"sta\nff":                      "control characters",
		"sta\x00ff":                    "control characters",
		"sta\xffff":                    "UTF-8",
	} {
		err := groups.ValidateName(name)
		if want == "" {
			if err != nil {
				t.Errorf("%.20q: %v, want it taken", name, err)
			}
			continue
		}
		if refused, ok := errors.AsType[*groups.NameError](err); !ok || !strings.Contains(refused.Reason, want) {
			t.Errorf("%.20q: %v, want a NameError for %s", name, err, want)
		}
	}
}

func TestACreatedGroupHasAnIDOfItsOwnAndItsNameComposed(t *testing.T) {
	s, db, _ := newService(t, sqltest.Response{Affected: 1}, sqltest.Response{Affected: 1})
	ids := map[string]bool{}
	for range 2 {
		g, err := s.Create(t.Context(), db, "e\u0301quipe")
		if err != nil {
			t.Fatal(err)
		}
		if id, err := uuid.Parse(g.ID); err != nil || id.String() != g.ID || ids[g.ID] {
			t.Errorf("the id is %q, %v, want a new UUID in lower case", g.ID, err)
		}
		if ids[g.ID] = true; g.Name != "\u00e9quipe" {
			t.Errorf("the name is %+q, want it composed", g.Name)
		}
	}
}

func TestATakenNameAndAMissingGroupSaySo(t *testing.T) {
	taken := sqltest.Response{Err: sqlate.ErrUniqueViolation}
	none := sqltest.Response{Columns: []string{"id", "name"}}
	noID := sqltest.Response{Columns: []string{"id"}}
	for name, c := range map[string]struct {
		response sqltest.Response
		run      func(*groups.Service, *sqlate.DB) error
		want     error
	}{
		"a create with a taken name": {taken, func(s *groups.Service, db *sqlate.DB) error {
			_, err := s.Create(t.Context(), db, "staff")
			return err
		}, groups.ErrNameTaken},
		"a rename to a taken name": {taken, func(s *groups.Service, db *sqlate.DB) error {
			return s.Rename(t.Context(), db, groupID, "staff")
		}, groups.ErrNameTaken},
		"a rename of a missing group": {sqltest.Response{}, func(s *groups.Service, db *sqlate.DB) error {
			return s.Rename(t.Context(), db, groupID, "staff")
		}, groups.ErrNotFound},
		"finding a missing group": {none, func(s *groups.Service, db *sqlate.DB) error {
			_, err := s.Find(t.Context(), db, groupID)
			return err
		}, groups.ErrNotFound},
		"holding a missing group": {noID, func(s *groups.Service, db *sqlate.DB) error {
			_, err := sqlate.Transact(t.Context(), db, func(tx *sqlate.Tx) (struct{}, error) {
				return struct{}{}, s.Hold(t.Context(), tx, groupID)
			}, nil)
			return err
		}, groups.ErrNotFound},
		"deleting a missing group": {sqltest.Response{}, func(s *groups.Service, db *sqlate.DB) error {
			_, err := sqlate.Transact(t.Context(), db, func(tx *sqlate.Tx) (struct{}, error) {
				return struct{}{}, s.Delete(t.Context(), tx, groupID)
			}, nil)
			return err
		}, groups.ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			s, db, _ := newService(t, c.response)
			if err := c.run(s, db); !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
		})
	}
}

func TestANestingIsRecordedWithinTheLimitsAlone(t *testing.T) {
	const innerID = "01a275db-9d2e-70a4-ac85-90dc5cc3327b"
	for name, c := range map[string]struct {
		cycle  bool
		groups int64
		want   error
	}{
		"the longest chain":      {false, groups.MaxChain, nil},
		"one group past it":      {false, groups.MaxChain + 1, groups.ErrChainTooLong},
		"a cycle":                {true, 2, groups.ErrCycle},
		"a cycle past the limit": {true, 2 * groups.MaxChain, groups.ErrCycle},
	} {
		t.Run(name, func(t *testing.T) {
			s, db, recorder := newService(t, sqltest.Response{
				Columns: []string{"cycle", "groups"}, Rows: [][]driver.Value{{c.cycle, c.groups}},
			}, sqltest.Response{Affected: 1})
			_, err := sqlate.Transact(t.Context(), db, func(tx *sqlate.Tx) (struct{}, error) {
				return struct{}{}, s.Nest(t.Context(), tx, groupID, innerID)
			}, nil)
			if !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
			written := slices.ContainsFunc(recorder.Calls(), func(call sqltest.Call) bool { return strings.Contains(call.SQL, "INSERT INTO spike_nested_group") })
			if written != (c.want == nil) {
				t.Errorf("the nesting was recorded: %v, want %v", written, c.want == nil)
			}
		})
	}
}

func TestEnsureRefusesANameThatCannotBe(t *testing.T) {
	s, _, recorder := newService(t)
	if _, err := s.Ensure(t.Context(), ""); !errors.As(err, new(*groups.NameError)) {
		t.Errorf("error %v, want a NameError", err)
	}
	if calls := recorder.Calls(); len(calls) != 0 {
		t.Errorf("PostgreSQL was sent %+v", calls)
	}
}

func TestAListRefusesACursorItDidNotIssue(t *testing.T) {
	s, _, _ := newService(t)
	if _, err := s.List(t.Context(), groups.Page{Size: 10, After: "forged"}); !errors.Is(err, groups.ErrCursor) {
		t.Errorf("error %v, want ErrCursor", err)
	}
	down := errors.New("down")
	s, _, _ = newService(t, sqltest.Response{Err: down})
	if _, err := s.List(t.Context(), groups.Page{Size: 10}); !errors.Is(err, down) || errors.Is(err, groups.ErrCursor) {
		t.Errorf("error %v, want %v alone", err, down)
	}
}

func TestVerifyPreparesWhatTheListRuns(t *testing.T) {
	s, _, recorder := newService(t, sqltest.WithTotal(sqltest.Response{
		Columns: []string{"id", "name"},
		Rows:    [][]driver.Value{{groupID, "staff"}},
	}, 1))
	if err := s.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	prepared := strings.Join(recorder.SQL(sqltest.OpPrepare), "\n")
	for _, table := range []string{"INSERT INTO spike_group", "UPDATE spike_group", "FOR KEY SHARE", "INSERT INTO spike_nested_group", "DELETE FROM spike_nested_group", "INSERT INTO spike_deleted_group", "FROM spike_deleted_group d", "DELETE FROM spike_deleted_group", `COLLATE "C"`} {
		if !strings.Contains(prepared, table) {
			t.Errorf("Verify prepared nothing with %s:\n%s", table, prepared)
		}
	}
	listing, err := s.List(t.Context(), groups.Page{Size: 10})
	if err != nil || listing.Total != 1 || listing.Next != "" || !slices.Equal(listing.Groups, []groups.Group{{ID: groupID, Name: "staff"}}) {
		t.Errorf("the list is %+v, %v, want the one group", listing, err)
	}
}

func TestNewRequiresADatabase(t *testing.T) {
	defer func() {
		if got := recover(); got != "groups: New requires a DB" {
			t.Errorf("panic %v, want New's refusal", got)
		}
	}()
	_, _ = groups.New(nil)
}

func TestAnIDNoRecordCanHaveIsMissingAndReadsNothing(t *testing.T) {
	for _, id := range []string{"legacy/team", "", strings.ToUpper(groupID), "{" + groupID + "}"} {
		s, db, recorder := newService(t)
		if err := s.Hold(t.Context(), db, id); !errors.Is(err, groups.ErrNotFound) {
			t.Errorf("holding %q: %v, want ErrNotFound", id, err)
		}
		if calls := recorder.Calls(); len(calls) != 0 {
			t.Errorf("holding %q sent PostgreSQL %+v", id, calls)
		}
	}
}

func due(ids ...string) sqltest.Response {
	r := sqltest.Response{Columns: []string{"group_id"}}
	for _, id := range ids {
		r.Rows = append(r.Rows, []driver.Value{id})
	}
	return r
}

func TestASweepClearsEachDueGroupThenForgetsItAndGoesPastAFailure(t *testing.T) {
	forgotten, refused := sqltest.Response{Affected: 1}, errors.New("refused")
	start := uuid.Nil().String()
	for name, c := range map[string]struct {
		responses []sqltest.Response
		cleared   []string
		pages     []string
		more      bool
		want      error
	}{
		"nothing is due":                 {[]sqltest.Response{due()}, nil, []string{start}, false, nil},
		"fewer than a batch":             {[]sqltest.Response{due("a"), forgotten}, []string{"a"}, []string{start}, false, nil},
		"a batch":                        {[]sqltest.Response{due("a", "b"), forgotten, forgotten}, []string{"a", "b"}, []string{start}, true, nil},
		"a refused one, then those past": {[]sqltest.Response{due("a", "bad"), forgotten, due("c"), forgotten}, []string{"a", "bad", "c"}, []string{start, "bad"}, true, refused},
		"every one refused":              {[]sqltest.Response{due("bad", "bad"), due("bad")}, []string{"bad", "bad", "bad"}, []string{start, "bad"}, false, refused},
		"a forget that fails":            {[]sqltest.Response{due("a"), {Err: refused}}, []string{"a"}, []string{start}, false, refused},
		"a read that fails":              {[]sqltest.Response{{Err: refused}}, nil, []string{start}, false, refused},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, recorder := newService(t, c.responses...)
			var cleared []string
			more, err := s.Sweep(t.Context(), groups.SweepOptions{Batch: 2, Age: 5 * time.Second, Clear: func(_ context.Context, id string) error {
				cleared = append(cleared, id)
				if id == "bad" {
					return fmt.Errorf("clear %s: %w", id, refused)
				}
				return nil
			}})
			if more != c.more || !errors.Is(err, c.want) {
				t.Errorf("more %v, %v, want %v, %v", more, err, c.more, c.want)
			}
			if !slices.Equal(cleared, c.cleared) {
				t.Errorf("cleared %q, want %q", cleared, c.cleared)
			}
			var pages []string
			for _, call := range recorder.Calls() {
				if call.Op == sqltest.OpQuery {
					if !slices.Equal(call.Args[1:], []any{5.0, 2}) {
						t.Errorf("read a page with %v, want the age of 5 seconds and the batch of 2", call.Args)
					}
					pages = append(pages, fmt.Sprint(call.Args[0]))
				}
			}
			if !slices.Equal(pages, c.pages) {
				t.Errorf("read the pages after %q, want %q", pages, c.pages)
			}
		})
	}
}

func TestASweepStopsOnceItsContextEnds(t *testing.T) {
	s, _, _ := newService(t, due("a", "b"), sqltest.Response{Affected: 1})
	ctx, cancel := context.WithCancel(t.Context())
	var cleared []string
	more, err := s.Sweep(ctx, groups.SweepOptions{Batch: 5, Age: time.Second, Clear: func(_ context.Context, id string) error {
		cleared = append(cleared, id)
		cancel()
		return ctx.Err()
	}})
	if more || !errors.Is(err, context.Canceled) || !slices.Equal(cleared, []string{"a"}) {
		t.Errorf("more %v, %v, after clearing %q, want the first alone", more, err, cleared)
	}
}
