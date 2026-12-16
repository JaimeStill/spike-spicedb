package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/postgres"
)

const planLeftDrafts = `{"Item":{"Type":"document","ID":"plan"},` +
	`"Left":[{"Resource":{"Type":"document","ID":"plan"},"Relation":"folder",` +
	`"Subject":{"Type":"folder","ID":"drafts","Relation":""}}]}`

const planForStaff = `{"Item":{"Type":"document","ID":"plan"},"Left":null,` +
	`"Subject":{"Type":"group","ID":"staff","Relation":"member"}}`

var staff = access.Subject{Type: "group", ID: "staff", Relation: "member"}

func holding(data string, recorded time.Time) event.Event {
	return event.Event{ID: "1", Source: "test", Type: "test.changed", Time: recorded, Data: []byte(data)}
}

func longAgo() time.Time { return time.Now().Add(-time.Hour) }

func TestChange_KeepsItsJSONForm(t *testing.T) {
	item := document("plan")
	for want, change := range map[string]postgres.Change{
		planLeftDrafts: {Item: item, Left: []access.Relationship{in(item, "drafts")}},
		`{"Item":{"Type":"document","ID":"plan"},"Left":null}`: {Item: item},
		planForStaff: {Item: item, Subject: staff},
	} {
		got, err := json.Marshal(change)
		if err != nil || string(got) != want {
			t.Errorf("%+v is %s, %v, want %s", change, got, err, want)
		}
		var read postgres.Change
		if err := json.Unmarshal([]byte(want), &read); err != nil || !reflect.DeepEqual(read, change) {
			t.Errorf("%s reads as %+v, %v, want %+v", want, read, err, change)
		}
	}
}

func TestHandle_NarrowsTheStateToTheEventsSubject(t *testing.T) {
	for name, test := range map[string]struct {
		data string
		want access.Subject
	}{
		"one subject":                 {planForStaff, staff},
		"none, as an earlier release": {planLeftDrafts, access.Subject{}},
	} {
		t.Run(name, func(t *testing.T) {
			db, _ := scripted(t)
			var asked []access.Subject
			state := func(_ context.Context, _ sqlate.Session, _ access.Resource, subject access.Subject) ([]access.Update, error) {
				asked = append(asked, subject)
				return nil, nil
			}
			err := postgres.New(db, access.NewRelationships(newEngine()), state, postgres.Options{}).
				Handle(t.Context(), holding(test.data, longAgo()))
			if err != nil || !slices.Equal(asked, []access.Subject{test.want}) {
				t.Errorf("the state was asked about %+v, %v, want %+v once", asked, err, test.want)
			}
		})
	}
}

func TestHandle_AppliesTheChangeTheEventHolds(t *testing.T) {
	item := document("plan")
	db, _ := scripted(t)
	e := newEngine()
	err := postgres.New(db, access.NewRelationships(e), returning(touch(in(item, "final"))), postgres.Options{}).
		Handle(t.Context(), holding(planLeftDrafts, longAgo()))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	expectWrites(t, e, 1)
	if got, want := e.written()[0].Updates, []access.Update{touch(in(item, "final")), remove(in(item, "drafts"))}; !slices.Equal(got, want) {
		t.Errorf("wrote %+v, want %+v", got, want)
	}
}

func TestHandle_RefusesForGoodAnEventThatDoesNotDecode(t *testing.T) {
	const item = `"Item":{"Type":"document","ID":"plan"}`
	left := func(resource, relation, subject string) string {
		return `{` + item + `,"Left":[{"Resource":` + resource + `,"Relation":"` + relation + `","Subject":` + subject + `}]}`
	}
	const plan, drafts = `{"Type":"document","ID":"plan"}`, `{"Type":"folder","ID":"drafts"}`
	for name, test := range map[string]struct {
		data string
		want error
	}{
		"no data":                   {data: ""},
		"malformed JSON":            {data: `{"Item":`},
		"another shape":             {data: `{"grant":"viewer"}`},
		"an item with no type":      {data: `{"Item":{"ID":"plan"}}`},
		"an item with no id":        {data: `{"Item":{"Type":"document"}}`},
		"a subject with no type":    {data: `{` + item + `,"Subject":{"ID":"staff"}}`},
		"a subject with no id":      {data: `{` + item + `,"Subject":{"Type":"group","Relation":"member"}}`},
		"one left with no relation": {data: left(plan, "", drafts)},
		"one left to no type":       {data: left(plan, "folder", `{"ID":"drafts"}`)},
		"one left to no id":         {data: left(plan, "folder", `{"Type":"folder"}`)},
		"one left by another item":  {data: left(`{"Type":"document","ID":"budget"}`, "folder", drafts), want: postgres.ErrOtherItem},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, recorder := scripted(t)
				e := newEngine()
				start := time.Now()
				err := postgres.New(db, access.NewRelationships(e), returning(), postgres.Options{}).
					Handle(t.Context(), holding(test.data, start))
				if !event.IsPermanent(err) {
					t.Errorf("Handle: %v, want a permanent error", err)
				}
				if test.want != nil && !errors.Is(err, test.want) {
					t.Errorf("Handle: %v, want it to wrap %v", err, test.want)
				}
				if waited := time.Since(start); waited != 0 {
					t.Errorf("refused after %v, want at once", waited)
				}
				if calls := recorder.Calls(); len(calls) != 0 {
					t.Errorf("PostgreSQL took %+v, want nothing", calls)
				}
				expectWrites(t, e, 0)
			})
		})
	}
}

func TestHandle_LeavesEveryOtherFailureToBeRetried(t *testing.T) {
	failure := errors.New("out of reach")
	item := document("plan")
	for name, test := range map[string]struct {
		responses []sqltest.Response
		begin     error
		commit    error
		state     postgres.State
		before    func(context.Context) error
		want      error
	}{
		"PostgreSQL fails to begin":  {begin: failure, want: failure},
		"PostgreSQL fails to lock":   {responses: []sqltest.Response{{Err: failure}}, want: failure},
		"PostgreSQL fails to commit": {responses: []sqltest.Response{{}}, commit: failure, want: failure},
		"the state fails": {
			responses: []sqltest.Response{{}},
			state: func(context.Context, sqlate.Session, access.Resource, access.Subject) ([]access.Update, error) {
				return nil, failure
			},
			want: failure,
		},
		"the state is another item's": {
			responses: []sqltest.Response{{}},
			state:     returning(touch(in(document("budget"), "a"))),
			want:      postgres.ErrOtherItem,
		},
		"the engine fails": {
			responses: []sqltest.Response{{}},
			before:    func(context.Context) error { return failure },
			want:      failure,
		},
		"the engine times out": {
			responses: []sqltest.Response{{}},
			before:    func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
			want:      context.DeadlineExceeded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pool, recorder := sqltest.Open(t, test.responses...)
				recorder.FailBegin, recorder.FailCommit = test.begin, test.commit
				e := newEngine()
				e.before = test.before
				state := test.state
				if state == nil {
					state = returning(touch(in(item, "a")))
				}
				err := postgres.New(sqlate.Wrap(pool, sqltest.Dialect{}), access.NewRelationships(e), state, postgres.Options{}).
					Handle(t.Context(), holding(planLeftDrafts, longAgo()))
				if !errors.Is(err, test.want) || event.IsPermanent(err) {
					t.Errorf("Handle: %v, want an error that wraps %v and isn't permanent", err, test.want)
				}
			})
		})
	}
}

func TestHandle_WaitsUntilTheEventIsOlderThanTheDelay(t *testing.T) {
	for name, test := range map[string]struct {
		opts postgres.Options
		age  time.Duration
		none bool
		want time.Duration
	}{
		"just recorded":                  {want: 5 * time.Second},
		"recorded before":                {age: 4 * time.Second, want: time.Second},
		"as old as the delay":            {age: 5 * time.Second},
		"long past it":                   {age: time.Hour},
		"recorded by a clock ahead":      {age: -time.Hour, want: 5 * time.Second},
		"with no time":                   {none: true, want: 5 * time.Second},
		"under the caller's delay":       {opts: postgres.Options{Delay: time.Minute}, want: time.Minute},
		"under the caller's own timeout": {opts: postgres.Options{Timeout: time.Minute}, want: 63 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, _ := scripted(t)
				start := time.Now()
				var wrote time.Duration
				e := newEngine()
				e.before = func(context.Context) error {
					wrote = time.Since(start)
					return nil
				}
				recorded := start.Add(-test.age)
				if test.none {
					recorded = time.Time{}
				}
				if err := postgres.New(db, access.NewRelationships(e), returning(), test.opts).
					Handle(t.Context(), holding(planLeftDrafts, recorded)); err != nil {
					t.Fatalf("Handle: %v", err)
				}
				expectWrites(t, e, 1)
				if wrote != test.want {
					t.Errorf("wrote after %v, want %v", wrote, test.want)
				}
			})
		})
	}
}

func TestHandle_StopsWaitingWhenItsContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, recorder := scripted(t)
		e := newEngine()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := postgres.New(db, access.NewRelationships(e), returning(), postgres.Options{}).
			Handle(ctx, holding(planLeftDrafts, time.Now()))
		if !errors.Is(err, context.DeadlineExceeded) || event.IsPermanent(err) {
			t.Errorf("Handle: %v, want context.DeadlineExceeded, not permanent", err)
		}
		if calls := recorder.Calls(); len(calls) != 0 {
			t.Errorf("PostgreSQL took %+v, want nothing", calls)
		}
		expectWrites(t, e, 0)
	})
}

func TestHandleBound_IsTheDelayAndTheTimeout(t *testing.T) {
	db, _ := scripted(t)
	for want, opts := range map[time.Duration]postgres.Options{
		7 * time.Second:  {},
		11 * time.Second: {Timeout: time.Second, Delay: 10 * time.Second},
	} {
		if got := postgres.New(db, access.NewRelationships(newEngine()), returning(), opts).HandleBound(); got != want {
			t.Errorf("the bound under %+v is %v, want %v", opts, got, want)
		}
	}
}
