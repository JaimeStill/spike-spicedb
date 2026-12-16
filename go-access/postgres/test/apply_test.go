//go:build integration

package postgres_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/postgres"
)

type records struct {
	pool  *sql.DB
	db    *sqlate.DB
	reads atomic.Int64
}

func newRecords(t *testing.T) *records {
	t.Helper()
	pool := open(t)
	r := &records{pool: pool, db: sqlate.Wrap(pool, sqlatepg.Dialect{})}
	r.exec(t, "CREATE TABLE placement (type text, id text, folder text NOT NULL, PRIMARY KEY (type, id))")
	return r
}

func (r *records) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := r.db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func (r *records) place(t *testing.T, item access.Resource, folder string) {
	t.Helper()
	r.exec(t, `INSERT INTO placement (type, id, folder) VALUES ($1, $2, $3)
		ON CONFLICT (type, id) DO UPDATE SET folder = excluded.folder`, item.Type, item.ID, folder)
}

func (r *records) remove(t *testing.T, item access.Resource) {
	t.Helper()
	r.exec(t, "DELETE FROM placement WHERE type = $1 AND id = $2", item.Type, item.ID)
}

func (r *records) state(ctx context.Context, session sqlate.Session, item access.Resource, _ access.Subject) ([]access.Update, error) {
	r.reads.Add(1)
	folders, err := scan(session.QueryContext(ctx, "SELECT folder FROM placement WHERE type = $1 AND id = $2", item.Type, item.ID))
	var updates []access.Update
	for _, folder := range folders {
		updates = append(updates, touch(in(item, folder)))
	}
	return updates, err
}

func scan(rows *sql.Rows, err error) (values []string, _ error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (r *records) applier(e *engine) *postgres.Applier {
	return postgres.New(r.db, access.NewRelationships(e), r.state, postgres.Options{Timeout: failsafe})
}

const waitingForLocks = `SELECT l.pid::text FROM pg_locks l JOIN pg_database d ON d.oid = l.database
	WHERE d.datname = current_database() AND l.locktype = 'advisory' AND NOT l.granted`

func (r *records) awaitWaiters(t *testing.T, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), failsafe)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		pids, err := scan(r.db.QueryContext(ctx, waitingForLocks))
		if err != nil {
			t.Fatalf("wait for %d applies to wait for a lock: %v", want, err)
		}
		if len(pids) == want {
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("%d applies wait for a lock, want %d", len(pids), want)
		}
	}
}

type gate struct {
	arrived chan context.Context
	release func()
}

func hold(t *testing.T, e *engine) gate {
	t.Helper()
	released := make(chan struct{})
	g := gate{arrived: make(chan context.Context, 8), release: sync.OnceFunc(func() { close(released) })}
	t.Cleanup(g.release)
	e.before = func(ctx context.Context) error {
		g.arrived <- ctx
		<-released
		return nil
	}
	return g
}

func receive[T any](t *testing.T, what string, from <-chan T) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(failsafe):
		t.Fatalf("no %s within %v", what, failsafe)
		panic("unreachable")
	}
}

type applied struct {
	token string
	err   error
}

func start(ctx context.Context, applier *postgres.Applier, change postgres.Change) <-chan applied {
	done := make(chan applied, 1)
	go func() {
		token, err := applier.Apply(ctx, change)
		done <- applied{token, err}
	}()
	return done
}

func startClear(ctx context.Context, applier *postgres.Applier, item access.Resource) <-chan applied {
	done := make(chan applied, 1)
	go func() {
		token, err := applier.Clear(ctx, item)
		done <- applied{token, err}
	}()
	return done
}

func expectApplied(t *testing.T, what string, done <-chan applied, want string) {
	t.Helper()
	if got := receive(t, what, done); got.err != nil || got.token != want {
		t.Errorf("%s: %q, %v, want %q", what, got.token, got.err, want)
	}
}

func TestApply_WaitsForTheItemThenReadsItsLatestState(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine()
	held := hold(t, e)
	first := start(t.Context(), r.applier(e), postgres.Change{Item: item})
	receive(t, "first write", held.arrived)

	second := start(t.Context(), r.applier(e), postgres.Change{Item: item, Left: []access.Relationship{in(item, "a")}})
	r.awaitWaiters(t, 1)
	if reads := r.reads.Load(); reads != 1 {
		t.Errorf("%d state reads while the first apply holds the item, want 1", reads)
	}
	r.place(t, item, "b")

	held.release()
	expectApplied(t, "first apply", first, token(1))
	expectApplied(t, "second apply", second, token(2))
	expectWrites(t, e, 2)
	if !e.holds(in(item, "b")) {
		t.Errorf("the engine holds %v, want the folder b alone", e.links)
	}
}

func TestApply_DoesNotWaitForAnotherItem(t *testing.T) {
	item := document("plan")
	for name, other := range map[string]access.Resource{
		"another id":   document("budget"),
		"another type": {Type: "sheet", ID: item.ID},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRecords(t)
			r.place(t, item, "a")
			r.place(t, other, "a")
			stuck, free := newEngine(), newEngine()
			held := hold(t, stuck)
			first := start(t.Context(), r.applier(stuck), postgres.Change{Item: item})
			receive(t, "held write", held.arrived)

			expectApplied(t, "other item's apply", start(t.Context(), r.applier(free), postgres.Change{Item: other}), token(1))
			expectWrites(t, stuck, 0)

			held.release()
			expectApplied(t, "held apply", first, token(1))
		})
	}
}

func TestApply_ReadsTheStateInTheTransactionThatHoldsTheLock(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	var locks []string
	state := func(ctx context.Context, session sqlate.Session, _ access.Resource, _ access.Subject) (updates []access.Update, err error) {
		locks, err = scan(session.QueryContext(ctx,
			"SELECT mode FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory' AND granted"))
		return nil, err
	}
	if _, err := postgres.New(r.db, access.NewRelationships(newEngine()), state, postgres.Options{}).
		Apply(t.Context(), postgres.Change{Item: item}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if want := []string{"ExclusiveLock"}; !slices.Equal(locks, want) {
		t.Errorf("the state's session holds %v, want %v", locks, want)
	}
}

func TestApply_ReleasesTheItemAfterAFailure(t *testing.T) {
	failure := errors.New("engine down")
	item := document("plan")
	for name, test := range map[string]struct {
		timeout time.Duration
		state   func(postgres.State) postgres.State
		before  func(context.Context) error
		want    error
	}{
		"the write fails": {
			timeout: failsafe,
			before:  func(context.Context) error { return failure },
			want:    failure,
		},
		"the write times out": {
			timeout: time.Second,
			before:  func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
			want:    context.DeadlineExceeded,
		},
		"the read fails": {
			timeout: failsafe,
			state: func(postgres.State) postgres.State {
				return func(context.Context, sqlate.Session, access.Resource, access.Subject) ([]access.Update, error) {
					return nil, failure
				}
			},
			want: failure,
		},
		"the read times out": {
			timeout: time.Second,
			state: func(read postgres.State) postgres.State {
				return func(ctx context.Context, session sqlate.Session, item access.Resource, _ access.Subject) ([]access.Update, error) {
					<-ctx.Done()
					return read(ctx, session, item, access.Subject{})
				}
			},
			want: context.DeadlineExceeded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRecords(t)
			r.place(t, item, "a")
			e := newEngine()
			e.before = test.before
			state := r.state
			if test.state != nil {
				state = test.state(r.state)
			}
			got, err := postgres.New(r.db, access.NewRelationships(e), state, postgres.Options{Timeout: test.timeout}).
				Apply(t.Context(), postgres.Change{Item: item})
			if !errors.Is(err, test.want) || got != "" {
				t.Errorf("Apply: %q, %v, want no token and an error that wraps %v", got, err, test.want)
			}
			expectWrites(t, e, 0)

			e.before = nil
			expectApplied(t, "next apply", start(t.Context(), r.applier(e), postgres.Change{Item: item}), token(1))
		})
	}
}

func TestApply_StopsWaitingForTheItemWhenItsCallerGivesUp(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine()
	held := hold(t, e)
	first := start(t.Context(), r.applier(e), postgres.Change{Item: item})
	receive(t, "first write", held.arrived)

	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	second := start(ctx, r.applier(e), postgres.Change{Item: item})
	r.awaitWaiters(t, 1)
	giveUp()
	if got := receive(t, "abandoned apply", second); !errors.Is(got.err, context.Canceled) {
		t.Errorf("abandoned apply: %q, %v, want context.Canceled", got.token, got.err)
	}
	r.awaitWaiters(t, 0)

	held.release()
	expectApplied(t, "first apply", first, token(1))
	expectWrites(t, e, 1)
	if reads := r.reads.Load(); reads != 1 {
		t.Errorf("%d state reads, want the first apply's alone", reads)
	}
}

type endable struct {
	context.Context
	done chan struct{}
	err  error
}

func (c *endable) Done() <-chan struct{} { return c.done }

func (c *endable) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (r *records) awaitConnectionWait(t *testing.T) {
	t.Helper()
	failed := time.After(failsafe)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for r.pool.Stats().WaitCount == 0 {
		select {
		case <-tick.C:
		case <-failed:
			t.Fatalf("no apply waits for a connection within %v", failsafe)
		}
	}
}

func TestApply_StopsWaitingForAConnectionWhenItsCallerGivesUp(t *testing.T) {
	item := document("plan")
	for name, want := range map[string]error{
		"canceled":          context.Canceled,
		"past its deadline": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRecords(t)
			r.place(t, item, "a")
			r.pool.SetMaxOpenConns(1)
			only, err := r.pool.Conn(t.Context())
			if err != nil {
				t.Fatalf("hold the only connection: %v", err)
			}
			release := sync.OnceValue(only.Close)
			t.Cleanup(func() { _ = release() })

			e := newEngine()
			caller := &endable{Context: t.Context(), done: make(chan struct{}), err: want}
			abandoned := start(caller, r.applier(e), postgres.Change{Item: item})
			r.awaitConnectionWait(t)
			close(caller.done)
			if got := receive(t, "abandoned apply", abandoned); !errors.Is(got.err, want) || got.token != "" {
				t.Errorf("abandoned apply: %q, %v, want no token and %v", got.token, got.err, want)
			}

			if err := release(); err != nil {
				t.Fatalf("release the only connection: %v", err)
			}
			if reads := r.reads.Load(); reads != 0 {
				t.Errorf("%d state reads, want 0", reads)
			}
			expectWrites(t, e, 0)
			expectApplied(t, "next apply", start(t.Context(), r.applier(e), postgres.Change{Item: item}), token(1))
		})
	}
}

func TestApply_FinishesAWriteInFlightWhenItsCallerGivesUp(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine()
	held := hold(t, e)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	first := start(ctx, r.applier(e), postgres.Change{Item: item})
	write := receive(t, "write", held.arrived)
	giveUp()
	if err := write.Err(); err != nil {
		t.Errorf("the write in flight was ended: %v", err)
	}
	second := start(t.Context(), r.applier(e), postgres.Change{Item: item})
	r.awaitWaiters(t, 1)

	held.release()
	expectApplied(t, "apply whose caller gave up", first, token(1))
	expectApplied(t, "next apply", second, token(2))
}

func TestApply_DeletesWhatADeletedItemLeft(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine(in(item, "a"))
	r.remove(t, item)
	applier := r.applier(e)
	for _, test := range []struct {
		name  string
		left  []access.Relationship
		token string
	}{
		{"with what it left", []access.Relationship{in(item, "a")}, token(1)},
		{"with nothing left", nil, ""},
		{"again", []access.Relationship{in(item, "a")}, token(2)},
	} {
		got, err := applier.Apply(t.Context(), postgres.Change{Item: item, Left: test.left})
		if err != nil || got != test.token {
			t.Errorf("%s: %q, %v, want %q", test.name, got, err, test.token)
		}
		if !e.holds() {
			t.Errorf("%s: the engine holds %v, want nothing", test.name, e.links)
		}
	}
}

type move struct {
	item     access.Resource
	from, to string
}

type apply func(*testing.T, *records, *engine, move)

func fromTheRecord(t *testing.T, r *records, e *engine, m move) {
	t.Helper()
	data, err := json.Marshal(postgres.Change{Item: m.item, Left: []access.Relationship{in(m.item, m.from)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.applier(e).Handle(t.Context(), holding(string(data), longAgo())); err != nil {
		t.Fatalf("handle %+v: %v", m, err)
	}
}

func asRecorded(t *testing.T, _ *records, e *engine, m move) {
	t.Helper()
	updates := []access.Update{touch(in(m.item, m.to)), remove(in(m.item, m.from))}
	if _, err := access.NewRelationships(e).Write(t.Context(), access.Write{Updates: updates}); err != nil {
		t.Fatalf("write %+v: %v", m, err)
	}
}

func moveTwiceAndReplayTheFirst(t *testing.T, apply apply) bool {
	t.Helper()
	r := newRecords(t)
	item := document("plan")
	first, second := move{item, "a", "b"}, move{item, "b", "c"}
	r.place(t, item, first.from)
	e := newEngine(in(item, first.from))
	for _, m := range []move{first, second} {
		r.place(t, m.item, m.to)
		apply(t, r, e, m)
	}
	if !e.holds(in(item, second.to)) {
		t.Fatalf("after both moves the engine holds %v, want the folder %s alone", e.links, second.to)
	}
	apply(t, r, e, first)
	return e.holds(in(item, second.to))
}

func TestHandle_ConvergesWhenAnEarlierMoveIsReplayed(t *testing.T) {
	if !moveTwiceAndReplayTheFirst(t, fromTheRecord) {
		t.Error("the engine's links don't match the record")
	}
}

func TestReplayedMove_DivergesWhenWrittenAsRecorded(t *testing.T) {
	if moveTwiceAndReplayTheFirst(t, asRecorded) {
		t.Error("the links match the record, so the replay can't tell Handle from a write of the recorded change")
	}
}
