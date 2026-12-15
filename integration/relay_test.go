//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-messaging/outbox"
	"github.com/standards-lab/sqlate"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/relay"
)

func (s *subject) relay(a applier, timeout time.Duration) (pass func() []error) {
	s.t.Helper()
	var reported []error
	r, err := relay.New(s.pool, s.box, a, time.Hour, outbox.RelayOptions{
		Timeout: timeout,
		Drain:   failsafe,
		Report:  func(_ context.Context, err error) { reported = append(reported, err) },
	})
	if err != nil {
		s.t.Fatalf("wire the relay: %v", err)
	}
	return func() []error {
		reported = nil
		ended, end := context.WithCancel(s.t.Context())
		end()
		if err := r.Receive(ended); err != nil {
			s.t.Errorf("the relay's pass: %v", err)
		}
		return reported
	}
}

func (s *subject) pass(a applier) []error {
	s.t.Helper()
	return s.relay(a, a.HandleBound()+failsafe)()
}

func (s *subject) expectPass(a applier) {
	s.t.Helper()
	if reported := s.pass(a); len(reported) != 0 {
		s.t.Fatalf("the relay's pass reported %v", reported)
	}
	s.expectOutbox(outboxRows{published: s.rows().total()})
}

type outboxRows struct {
	pending, published, quarantined int
}

func (r outboxRows) total() int { return r.pending + r.published + r.quarantined }

func (s *subject) rows() outboxRows {
	s.t.Helper()
	var r outboxRows
	if err := s.pool.QueryRowContext(s.t.Context(), `SELECT
		count(*) FILTER (WHERE published_at IS NULL AND quarantined_at IS NULL),
		count(published_at), count(quarantined_at) FROM messaging_outbox`).Scan(&r.pending, &r.published, &r.quarantined); err != nil {
		s.t.Fatal(err)
	}
	return r
}

func (s *subject) expectOutbox(want outboxRows) {
	s.t.Helper()
	if got := s.rows(); got != want {
		s.t.Errorf("the outbox holds %+v, want %+v", got, want)
	}
}

func (s *subject) converged() bool {
	s.t.Helper()
	found := s.links()
	return found.linked != found.recorded
}

type heldSink struct {
	event.Sink[*sqlate.Tx]
	after func() error
}

func (h heldSink) Write(ctx context.Context, tx *sqlate.Tx, events ...event.Event) error {
	if err := h.Sink.Write(ctx, tx, events...); err != nil {
		return err
	}
	return h.after()
}

func (s *subject) serviceHolding(a changes.Applier, recorded func() error) *changes.Service {
	recorder := event.NewRecorder(heldSink{s.box.Sink(), recorded}, "integration", event.Options{Clock: longAgo})
	return changes.New(s.records.DB(), s.records, recorder, a)
}

func unreachableSpiceDB(t *testing.T) *spicedb.Client {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	down, err := spicedb.New(endpoint, "none")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = down.Close() })
	return down
}

func expectNotApplied(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, changes.ErrNotApplied) {
		t.Fatalf("%s: %v, want changes.ErrNotApplied", what, err)
	}
}

type change struct {
	name string
	run  func(*changes.Service, context.Context, string) (string, error)
	end  links
}

var (
	restricting   = change{"restrict", (*changes.Service).Restrict, restricted}
	unrestricting = change{"unrestrict", (*changes.Service).Unrestrict, inherits}
)

func (c change) start(s *subject, service *changes.Service) <-chan result {
	return start(s.t.Context(), func(ctx context.Context, id string) (string, error) {
		return c.run(service, ctx, id)
	}, s.below.ObjectId)
}

func (c change) on(s *subject, a changes.Applier) error {
	_, err := c.run(s.service(a), s.t.Context(), s.below.ObjectId)
	return err
}

func recordedFirstCommittedLast(t *testing.T, build appliers) *subject {
	t.Helper()
	s := newSubject(t)
	down := s.applier(unreachableSpiceDB(t))
	committing := newGate(t)
	first := unrestricting.start(s, s.serviceHolding(down, committing.hold))
	receive(t, "recorded unrestrict", committing.arrived)

	expectNotApplied(t, "restrict", restricting.on(s, down))
	s.expectEvents(s.restriction())
	s.expectPass(build(s, provider))
	s.expectLinks(restricted)

	committing.release()
	expectNotApplied(t, "unrestrict", receive(t, "unrestrict", first).err)
	s.expectEvents(s.lifting(), s.restriction())
	s.expectOutbox(outboxRows{pending: 1, published: 1})
	s.expectPass(build(s, provider))
	return s
}

func TestTheRelayConvergesWhenEventsCommitOutOfOrder(t *testing.T) {
	t.Parallel()
	recordedFirstCommittedLast(t, fromTheRecord).expectLinks(restricted)
}

func TestARelayThatAppliesRecordedChangesReopensTheDirectoryWhenEventsCommitOutOfOrder(t *testing.T) {
	t.Parallel()
	recordedFirstCommittedLast(t, asRecorded).expectLinks(links{recorded: true, linked: true})
}

type observedWriter struct {
	access.Writer
	after func()
}

func (w observedWriter) Write(ctx context.Context, write access.Write) (string, error) {
	token, err := w.Writer.Write(ctx, write)
	w.after()
	return token, err
}

func replayedAfterALaterChange(t *testing.T, build appliers) (*subject, []links) {
	t.Helper()
	s := newSubject(t)
	for _, c := range []change{restricting, unrestricting, restricting} {
		if err := c.on(s, build(s, provider)); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		s.expectLinks(c.end)
	}
	s.expectOutbox(outboxRows{pending: 3})
	var seen []links
	s.expectPass(build(s, observedWriter{provider, func() { seen = append(seen, s.links()) }}))
	return s, seen
}

func TestTheRelayNeverReopensADirectoryWhenItReplaysAnEarlierChange(t *testing.T) {
	t.Parallel()
	s, seen := replayedAfterALaterChange(t, fromTheRecord)
	if want := []links{restricted, restricted, restricted}; !slices.Equal(seen, want) {
		t.Errorf("after the relay's writes %+v, want %+v", seen, want)
	}
	s.expectLinks(restricted)
}

func TestARelayThatAppliesRecordedChangesReopensTheDirectoryWhenItReplaysOne(t *testing.T) {
	t.Parallel()
	_, seen := replayedAfterALaterChange(t, asRecorded)
	if want := []links{restricted, {recorded: true, linked: true}, restricted}; !slices.Equal(seen, want) {
		t.Errorf("after the relay's writes %+v, want %+v", seen, want)
	}
}

type race struct {
	first, last change
}

func (r race) String() string { return r.last.name + " commits last" }

var races = []race{{first: unrestricting, last: restricting}, {first: restricting, last: unrestricting}}

func (r race) run(t *testing.T, build appliers) *subject {
	t.Helper()
	s := newSubject(t)
	if err := restricting.on(s, s.applier(provider)); err != nil {
		t.Fatal(err)
	}

	firstCommit, firstWrite, lastCommit := newGate(t), newGate(t), newGate(t)
	first := r.first.start(s, s.serviceHolding(build(s, hookedWriter{provider, firstWrite.hold}), firstCommit.hold))
	receive(t, "recorded "+r.first.name, firstCommit.arrived)
	last := r.last.start(s, s.serviceHolding(build(s, provider), lastCommit.hold))
	s.await(r.last.name+" recorded or waiting for the "+r.first.name, func(ctx context.Context) bool {
		return len(lastCommit.arrived) > 0 || s.waiting(ctx)
	})

	firstCommit.release()
	receive(t, r.first.name+" at its SpiceDB write", firstWrite.arrived)
	lastCommit.release()
	s.awaitDoneOrWaiting(last)
	firstWrite.release()
	for name, done := range map[string]<-chan result{r.first.name: first, r.last.name: last} {
		if got := receive(t, name, done); got.err != nil {
			t.Fatalf("%s: %v", name, got.err)
		}
	}
	return s
}

func TestARestrictRacingAnUnrestrictConverges(t *testing.T) {
	t.Parallel()
	for _, r := range races {
		t.Run(r.String(), func(t *testing.T) {
			t.Parallel()
			s := r.run(t, fromTheRecord)
			s.expectLinks(r.last.end)
			s.expectPass(s.applier(provider))
			s.expectLinks(r.last.end)
		})
	}
}

func TestARestrictRacingAnUnrestrictDivergesWhenEachAppliesItsRecordedChange(t *testing.T) {
	t.Parallel()
	for _, r := range races {
		t.Run(r.String(), func(t *testing.T) {
			t.Parallel()
			s := r.run(t, asRecorded)
			if s.links().recorded != r.last.end.recorded {
				t.Fatalf("recorded as restricted %v, want the %s's %v", s.links().recorded, r.last.name, r.last.end.recorded)
			}
			if s.converged() {
				t.Error("the links match the record, so the race can't tell an apply from the recorded change")
			}
		})
	}
}

var outages = []struct {
	change
	start   []change
	partway links
}{
	{restricting, nil, links{recorded: true, linked: true}},
	{unrestricting, []change{restricting}, links{recorded: false, linked: false}},
}

func TestTheRelayAppliesAChangeRecordedWhileSpiceDBWasUnreachable(t *testing.T) {
	t.Parallel()
	for _, o := range outages {
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			up, down := s.applier(provider), s.applier(unreachableSpiceDB(t))
			for _, c := range o.start {
				if err := c.on(s, up); err != nil {
					t.Fatal(err)
				}
				s.expectPass(up)
			}
			published := s.rows().published

			expectNotApplied(t, o.name, o.on(s, down))
			s.expectLinks(o.partway)

			reported := s.pass(down)
			if len(reported) != 1 {
				t.Fatalf("a pass during the outage reported %v, want one failure", reported)
			}
			if failed, ok := errors.AsType[*outbox.PublishError](reported[0]); !ok || status.Code(failed.Err) != codes.Unavailable {
				t.Errorf("a pass during the outage reported %v, want an outbox.PublishError that SpiceDB is unavailable", reported[0])
			}
			s.expectOutbox(outboxRows{pending: 1, published: published})
			s.expectLinks(o.partway)

			s.expectPass(up)
			s.expectLinks(o.end)
		})
	}
}

func TestAChangeRecordedWhileSpiceDBWasUnreachableStaysUnappliedWithNoRelay(t *testing.T) {
	t.Parallel()
	for _, o := range outages {
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			for _, c := range o.start {
				if err := c.on(s, s.applier(provider)); err != nil {
					t.Fatal(err)
				}
			}
			expectNotApplied(t, o.name, o.on(s, s.applier(unreachableSpiceDB(t))))
			s.expectLinks(o.partway)
		})
	}
}

func TestTheRelayQuarantinesOnlyAnEventItCannotDecode(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	other := accesspg.Change{Item: s.item(), Left: []access.Relationship{{
		Resource: access.Resource{Type: s.above.ObjectType, ID: s.above.ObjectId},
		Relation: "access_parent",
		Subject:  access.Subject{Type: s.root.ObjectType, ID: s.root.ObjectId},
	}}}
	raise := s.recorder.Emit(t.Context(), func(_ *sqlate.Tx, q *event.Queue) (struct{}, error) {
		event.Define[string]("spike.test.malformed").Raise(q, "", "not a change", event.RaiseOptions{})
		event.Define[accesspg.Change]("spike.test.other").Raise(q, "", other, event.RaiseOptions{})
		return struct{}{}, nil
	})
	if _, err := sqlate.Transact(t.Context(), s.records.DB(), raise, nil); err != nil {
		t.Fatal(err)
	}
	expectNotApplied(t, "restrict", restricting.on(s, s.applier(unreachableSpiceDB(t))))

	reported := s.pass(s.applier(provider))
	for _, err := range reported {
		if _, ok := errors.AsType[*outbox.QuarantineError](err); !ok {
			t.Errorf("the pass reported %v, want only outbox.QuarantineErrors", err)
		}
	}
	if len(reported) != 2 || !errors.Is(reported[1], accesspg.ErrOtherItem) {
		t.Errorf("the pass reported %v, want two, the second for another item's relationship", reported)
	}
	s.expectOutbox(outboxRows{published: 1, quarantined: 2})
	s.expectLinks(restricted)
}

func TestTheRelayRunsOnAPoolOfTwoConnections(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	expectNotApplied(t, "restrict", restricting.on(s, s.applier(unreachableSpiceDB(t))))
	s.pool.SetMaxOpenConns(2)
	s.expectPass(s.applier(provider))
	s.expectLinks(restricted)
}

type lateWriter struct {
	access.Writer
	late chan access.Write
}

func (w lateWriter) Write(ctx context.Context, write access.Write) (string, error) {
	w.late <- write
	<-ctx.Done()
	return "", fmt.Errorf("no answer from SpiceDB: %w", ctx.Err())
}

func (w lateWriter) land(t *testing.T) {
	t.Helper()
	if _, err := w.Writer.Write(t.Context(), receive(t, "timed-out write", w.late)); err != nil {
		t.Fatalf("land the timed-out write: %v", err)
	}
}

func timedOutWriteLandsAfterANewerOne(t *testing.T, recorded func() time.Time) *subject {
	t.Helper()
	const writeTimeout = 2 * time.Second
	s := newSubject(t)
	s.recorder = event.NewRecorder(s.box.Sink(), "integration", event.Options{Clock: recorded})
	if err := restricting.on(s, s.applier(provider)); err != nil {
		t.Fatal(err)
	}

	writer := lateWriter{provider, make(chan access.Write, 1)}
	err := unrestricting.on(s, s.applierWith(writer, accesspg.Options{}))
	if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unrestrict: %v, want changes.ErrNotApplied for its deadline", err)
	}
	if err := restricting.on(s, s.applier(provider)); err != nil {
		t.Fatal(err)
	}
	newer := time.Now()
	s.expectLinks(restricted)

	pass := s.relay(s.applierWith(provider, accesspg.Options{}), 0)
	done := make(chan []error, 1)
	go func() { done <- pass() }()
	s.await("pass finished or newer event older than the write's timeout", func(context.Context) bool {
		return len(done) > 0 || time.Since(newer) > writeTimeout
	})
	writer.land(t)
	if reported := receive(t, "relay's pass", done); len(reported) != 0 {
		t.Fatalf("the relay's pass reported %v", reported)
	}
	s.expectOutbox(outboxRows{published: 3})
	return s
}

func TestTheRelayCorrectsATimedOutWriteThatLandsAfterANewerOne(t *testing.T) {
	t.Parallel()
	timedOutWriteLandsAfterANewerOne(t, time.Now).expectLinks(restricted)
}

func TestATimedOutWriteThatLandsLateReopensTheDirectoryWhenTheRelayDoesNotWait(t *testing.T) {
	t.Parallel()
	timedOutWriteLandsAfterANewerOne(t, longAgo).expectLinks(links{recorded: true, linked: true})
}
