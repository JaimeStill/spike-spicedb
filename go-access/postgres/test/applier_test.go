package postgres_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/postgres"
)

func scripted(t *testing.T) (*sqlate.DB, *sqltest.Recorder) {
	t.Helper()
	pool, recorder := sqltest.Open(t, sqltest.Response{})
	return sqlate.Wrap(pool, sqltest.Dialect{}), recorder
}

func returning(updates ...access.Update) postgres.State {
	return func(context.Context, sqlate.Session, access.Resource, access.Subject) ([]access.Update, error) {
		return updates, nil
	}
}

func TestNew_PanicsOnAWiringMistake(t *testing.T) {
	db, _ := scripted(t)
	relationships := access.NewRelationships(newEngine())
	state := returning()
	for want, build := range map[string]func(){
		"postgres: New requires a DB":                               func() { postgres.New(nil, relationships, state, postgres.Options{}) },
		"postgres: New requires a Relationships":                    func() { postgres.New(db, nil, state, postgres.Options{}) },
		"postgres: New requires a State":                            func() { postgres.New(db, relationships, nil, postgres.Options{}) },
		"postgres: New requires an Options.Timeout of zero or more": func() { postgres.New(db, relationships, state, postgres.Options{Timeout: -1}) },
		"postgres: New requires an Options.Delay longer than the timeout": func() {
			postgres.New(db, relationships, state, postgres.Options{Timeout: time.Second, Delay: time.Second})
		},
	} {
		t.Run(want, func(t *testing.T) {
			defer func() {
				if got := recover(); got != want {
					t.Errorf("recovered %v, want %q", got, want)
				}
			}()
			build()
		})
	}
}

func TestVerify_PreparesTheLockAndRunsNothing(t *testing.T) {
	db, recorder := scripted(t)
	e := newEngine()
	if err := postgres.New(db, access.NewRelationships(e), returning(), postgres.Options{}).Verify(t.Context()); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	calls := recorder.Calls()
	if len(calls) != 1 || calls[0].Op != sqltest.OpPrepare || !strings.Contains(calls[0].SQL, "pg_advisory_xact_lock") {
		t.Errorf("PostgreSQL took %+v, want one prepare of the lock", calls)
	}
	expectWrites(t, e, 0)
}

func TestVerify_ReportsALockTheDatabaseRefuses(t *testing.T) {
	failure := errors.New("no function pg_advisory_xact_lock")
	db, recorder := scripted(t)
	recorder.FailPrepare = func(string) error { return failure }
	err := postgres.New(db, access.NewRelationships(newEngine()), returning(), postgres.Options{}).Verify(t.Context())
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), "lock_item") {
		t.Errorf("Verify: %v, want an error that wraps %v and names lock_item", err, failure)
	}
}

func TestApply_WritesTheStateAndDeletesWhatWasLeft(t *testing.T) {
	item := document("plan")
	a, b, c := in(item, "a"), in(item, "b"), in(item, "c")
	for _, test := range []struct {
		name  string
		state []access.Update
		left  []access.Relationship
		want  []access.Update
	}{
		{"the state alone", []access.Update{touch(a), remove(b)}, nil, []access.Update{touch(a), remove(b)}},
		{"a relationship left", []access.Update{touch(b)}, []access.Relationship{a}, []access.Update{touch(b), remove(a)}},
		{"two left", []access.Update{touch(c)}, []access.Relationship{a, b}, []access.Update{touch(c), remove(a), remove(b)}},
		{"one left that the state requires", []access.Update{touch(a)}, []access.Relationship{a}, []access.Update{touch(a)}},
		{"one left that the state deletes", []access.Update{remove(a)}, []access.Relationship{a}, []access.Update{remove(a)}},
		{"one left named twice", []access.Update{touch(b)}, []access.Relationship{a, a}, []access.Update{touch(b), remove(a)}},
		{"no state", nil, []access.Relationship{a}, []access.Update{remove(a)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, _ := scripted(t)
			e := newEngine()
			applier := postgres.New(db, access.NewRelationships(e), returning(test.state...), postgres.Options{})
			got, err := applier.Apply(t.Context(), postgres.Change{Item: item, Left: test.left})
			if err != nil || got != token(1) {
				t.Fatalf("Apply: %q, %v, want %q", got, err, token(1))
			}
			expectWrites(t, e, 1)
			if write := e.written()[0]; !slices.Equal(write.Updates, test.want) || len(write.Preconditions) != 0 {
				t.Errorf("wrote %+v, want the updates %+v alone", write, test.want)
			}
		})
	}
}

func TestApply_WritesNothingWhenNothingIsRequiredOrLeft(t *testing.T) {
	db, _ := scripted(t)
	e := newEngine()
	got, err := postgres.New(db, access.NewRelationships(e), returning(), postgres.Options{}).
		Apply(t.Context(), postgres.Change{Item: document("plan")})
	if err != nil || got != "" {
		t.Errorf("Apply: %q, %v, want no token and no error", got, err)
	}
	expectWrites(t, e, 0)
}

func TestApply_RefusesARelationshipOfAnotherItemLeft(t *testing.T) {
	item := document("plan")
	for name, other := range map[string]access.Resource{
		"another id":   document("budget"),
		"another type": {Type: "sheet", ID: item.ID},
	} {
		t.Run(name, func(t *testing.T) {
			db, recorder := scripted(t)
			e := newEngine()
			_, err := postgres.New(db, access.NewRelationships(e), returning(touch(in(item, "a"))), postgres.Options{}).
				Apply(t.Context(), postgres.Change{Item: item, Left: []access.Relationship{in(item, "b"), in(other, "b")}})
			if !errors.Is(err, postgres.ErrOtherItem) {
				t.Errorf("Apply: %v, want ErrOtherItem", err)
			}
			if calls := recorder.Calls(); len(calls) != 0 {
				t.Errorf("PostgreSQL took %+v, want nothing", calls)
			}
			expectWrites(t, e, 0)
		})
	}
}

func TestApply_RefusesAStateOfAnotherItem(t *testing.T) {
	item, other := document("plan"), document("budget")
	for name, update := range map[string]access.Update{
		"touch":  touch(in(other, "a")),
		"delete": remove(in(other, "a")),
	} {
		t.Run(name, func(t *testing.T) {
			db, _ := scripted(t)
			e := newEngine()
			_, err := postgres.New(db, access.NewRelationships(e), returning(touch(in(item, "a")), update), postgres.Options{}).
				Apply(t.Context(), postgres.Change{Item: item})
			if !errors.Is(err, postgres.ErrOtherItem) {
				t.Errorf("Apply: %v, want ErrOtherItem", err)
			}
			expectWrites(t, e, 0)
		})
	}
}

func TestApply_WritesNothingWhenPostgreSQLFails(t *testing.T) {
	failure := errors.New("no server")
	read := func(ctx context.Context, session sqlate.Session, item access.Resource, _ access.Subject) ([]access.Update, error) {
		_, err := session.ExecContext(ctx, "SELECT folder")
		return []access.Update{touch(in(item, "a"))}, err
	}
	for name, script := range map[string]struct {
		responses []sqltest.Response
		begin     error
	}{
		"begin":    {begin: failure},
		"the lock": {responses: []sqltest.Response{{Err: failure}}},
		"the read": {responses: []sqltest.Response{{}, {Err: failure}}},
	} {
		t.Run(name, func(t *testing.T) {
			pool, recorder := sqltest.Open(t, script.responses...)
			recorder.FailBegin = script.begin
			e := newEngine()
			_, err := postgres.New(sqlate.Wrap(pool, sqltest.Dialect{}), access.NewRelationships(e), read, postgres.Options{}).
				Apply(t.Context(), postgres.Change{Item: document("plan")})
			if !errors.Is(err, failure) {
				t.Errorf("Apply: %v, want it to wrap %v", err, failure)
			}
			expectWrites(t, e, 0)
		})
	}
}

func TestApply_WithholdsTheTokenWhenTheLockMayHaveBeenLost(t *testing.T) {
	failure := errors.New("connection lost")
	db, recorder := scripted(t)
	recorder.FailCommit = failure
	e := newEngine()
	got, err := postgres.New(db, access.NewRelationships(e), returning(touch(in(document("plan"), "a"))), postgres.Options{}).
		Apply(t.Context(), postgres.Change{Item: document("plan")})
	if !errors.Is(err, failure) || got != "" {
		t.Errorf("Apply: %q, %v, want no token and an error that wraps %v", got, err, failure)
	}
	expectWrites(t, e, 1)
}

func TestApply_ReadsCommittedWhateverTheDatabasesDefault(t *testing.T) {
	db, recorder := scripted(t)
	_, err := postgres.New(db, access.NewRelationships(newEngine()), returning(), postgres.Options{}).
		Apply(t.Context(), postgres.Change{Item: document("plan")})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := recorder.Calls()[0]; got.Op != sqltest.OpBegin || got.TxOptions.Isolation != driver.IsolationLevel(sql.LevelReadCommitted) {
		t.Errorf("the first call is %+v, want a begin at read committed", got)
	}
}

func TestApply_BoundsTheReadAndTheWriteTogether(t *testing.T) {
	for name, test := range map[string]struct {
		opts postgres.Options
		want time.Duration
	}{
		"default":      {postgres.Options{}, 2 * time.Second},
		"the caller's": {postgres.Options{Timeout: time.Hour}, time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			db, _ := scripted(t)
			var read, write time.Time
			e := newEngine()
			e.before = func(ctx context.Context) error {
				write, _ = ctx.Deadline()
				return nil
			}
			state := func(ctx context.Context, _ sqlate.Session, item access.Resource, _ access.Subject) ([]access.Update, error) {
				read, _ = ctx.Deadline()
				return []access.Update{touch(in(item, "a"))}, nil
			}
			start := time.Now()
			if _, err := postgres.New(db, access.NewRelationships(e), state, test.opts).
				Apply(t.Context(), postgres.Change{Item: document("plan")}); err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if end := time.Now(); read.Before(start.Add(test.want)) || read.After(end.Add(test.want)) {
				t.Errorf("the read's deadline is %v after the start, want %v", read.Sub(start), test.want)
			}
			if !write.Equal(read) {
				t.Errorf("the write's deadline is %v from the read's, want the same", write.Sub(read))
			}
		})
	}
}

func unread(t *testing.T) postgres.State {
	return func(context.Context, sqlate.Session, access.Resource, access.Subject) ([]access.Update, error) {
		t.Error("the state was read")
		return nil, nil
	}
}

func TestClear_LocksTheItemAndClearsItWithoutItsState(t *testing.T) {
	item := document("plan")
	db, recorder := scripted(t)
	e := newEngine(in(item, "a"), in(document("budget"), "a"))
	got, err := postgres.New(db, access.NewRelationships(e), unread(t), postgres.Options{}).Clear(t.Context(), item)
	if err != nil || got != clearing(1) {
		t.Errorf("Clear: %q, %v, want %q", got, err, clearing(1))
	}
	expectClearings(t, e, item)
	expectWrites(t, e, 0)
	calls := recorder.Calls()
	if len(calls) == 0 || calls[0].Op != sqltest.OpBegin || calls[0].TxOptions.Isolation != driver.IsolationLevel(sql.LevelReadCommitted) {
		t.Errorf("PostgreSQL took %+v, want a begin at read committed first", calls)
	}
	if !slices.ContainsFunc(calls, func(c sqltest.Call) bool { return strings.Contains(c.SQL, "pg_advisory_xact_lock") }) {
		t.Errorf("PostgreSQL took %+v, want the item's lock among them", calls)
	}
}

func TestClear_ClearsNothingWithoutTheLock(t *testing.T) {
	failure := errors.New("no server")
	for name, script := range map[string]struct {
		response sqltest.Response
		begin    error
	}{
		"begin":    {begin: failure},
		"the lock": {response: sqltest.Response{Err: failure}},
	} {
		t.Run(name, func(t *testing.T) {
			pool, recorder := sqltest.Open(t, script.response)
			recorder.FailBegin = script.begin
			e := newEngine()
			_, err := postgres.New(sqlate.Wrap(pool, sqltest.Dialect{}), access.NewRelationships(e), unread(t), postgres.Options{}).
				Clear(t.Context(), document("plan"))
			if !errors.Is(err, failure) {
				t.Errorf("Clear: %v, want it to wrap %v", err, failure)
			}
			expectClearings(t, e)
		})
	}
}

func TestClear_WithholdsTheTokenWhenTheLockMayHaveBeenLost(t *testing.T) {
	failure := errors.New("connection lost")
	db, recorder := scripted(t)
	recorder.FailCommit = failure
	got, err := postgres.New(db, access.NewRelationships(newEngine()), unread(t), postgres.Options{}).Clear(t.Context(), document("plan"))
	if !errors.Is(err, failure) || got != "" {
		t.Errorf("Clear: %q, %v, want no token and an error that wraps %v", got, err, failure)
	}
}

func TestClear_RefusesAnIncompleteItem(t *testing.T) {
	db, _ := scripted(t)
	e := newEngine()
	_, err := postgres.New(db, access.NewRelationships(e), unread(t), postgres.Options{}).Clear(t.Context(), access.Resource{Type: "document"})
	if !errors.Is(err, access.ErrIncompleteObject) {
		t.Errorf("Clear: %v, want ErrIncompleteObject", err)
	}
	expectClearings(t, e)
}

func TestClear_IsBoundedByTheTimeoutAlone(t *testing.T) {
	db, _ := scripted(t)
	e := newEngine()
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	var deadline time.Time
	e.before = func(clearing context.Context) error {
		deadline, _ = clearing.Deadline()
		giveUp()
		return clearing.Err()
	}
	start := time.Now()
	if _, err := postgres.New(db, access.NewRelationships(e), unread(t), postgres.Options{Timeout: time.Hour}).Clear(ctx, document("plan")); err != nil {
		t.Errorf("Clear: %v, want a clearing under way to finish", err)
	}
	if end := time.Now(); deadline.Before(start.Add(time.Hour)) || deadline.After(end.Add(time.Hour)) {
		t.Errorf("the clearing's deadline is %v after the start, want %v", deadline.Sub(start), time.Hour)
	}
}
