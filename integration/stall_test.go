//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/standards-lab/go-core/event"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
)

type recordedApplier struct {
	relationships *access.Relationships
	opened        access.Relationship
}

func (a recordedApplier) Apply(ctx context.Context, change accesspg.Change) (string, error) {
	update := access.Update{Operation: access.Touch, Relationship: a.opened}
	if len(change.Left) > 0 {
		update.Operation = access.Delete
	}
	return a.relationships.Write(ctx, access.Write{Updates: []access.Update{update}})
}

func (a recordedApplier) Clear(ctx context.Context, item access.Resource) (string, error) {
	return a.relationships.Clear(ctx, item)
}

func (a recordedApplier) Handle(ctx context.Context, e event.Event) error {
	var change accesspg.Change
	if err := json.Unmarshal(e.Data, &change); err != nil {
		return err
	}
	_, err := a.Apply(ctx, change)
	return err
}

func (recordedApplier) HandleBound() time.Duration { return 0 }

type appliers func(s *subject, writer access.Writer) applier

func fromTheRecord(s *subject, writer access.Writer) applier {
	return s.applier(writer)
}

func asRecorded(s *subject, writer access.Writer) applier {
	return recordedApplier{access.NewRelationships(writer), s.inherited()}
}

type stall struct {
	name    string
	stalled func(s *subject, build appliers, hold func() error) changes.Applier
}

var stalls = []stall{
	{"after its commit", func(s *subject, build appliers, hold func() error) changes.Applier {
		return hookedApplier{build(s, provider), hold}
	}},
	{"in its SpiceDB write", func(s *subject, build appliers, hold func() error) changes.Applier {
		return build(s, hookedWriter{provider, hold})
	}},
}

type result struct {
	token string
	err   error
}

func start(ctx context.Context, run func(context.Context, string) (string, error), id string) <-chan result {
	done := make(chan result, 1)
	go func() {
		token, err := run(ctx, id)
		done <- result{token, err}
	}()
	return done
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

func (s *subject) await(what string, reached func(context.Context) bool) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), failsafe)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !reached(ctx) {
		select {
		case <-tick.C:
		case <-ctx.Done():
			s.t.Fatalf("no %s within %v", what, failsafe)
		}
	}
}

func (s *subject) awaitDoneOrWaiting(done <-chan result) {
	s.t.Helper()
	s.await("later change finished or waiting for the directory", func(ctx context.Context) bool {
		return len(done) > 0 || s.waiting(ctx)
	})
}

func (s *subject) waiting(ctx context.Context) bool {
	s.t.Helper()
	return lockAwaited(ctx, s.t, s.pool)
}

func lockAwaited(ctx context.Context, t *testing.T, pool *sql.DB) bool {
	t.Helper()
	var waiting bool
	if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks l
		JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE a.datname = current_database() AND NOT l.granted)`).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

type gate struct {
	arrived chan struct{}
	release func()
	hold    func() error
}

func newGate(t *testing.T) gate {
	t.Helper()
	arrived, released := make(chan struct{}, 8), make(chan struct{})
	g := gate{arrived: arrived, release: sync.OnceFunc(func() { close(released) })}
	g.hold = func() error {
		arrived <- struct{}{}
		<-released
		return nil
	}
	t.Cleanup(g.release)
	return g
}

func stalledUnrestrictThenRestrict(t *testing.T, at stall, build appliers) (*subject, string) {
	t.Helper()
	s := newSubject(t)
	if err := restricting.on(s, s.applier(provider)); err != nil {
		t.Fatal(err)
	}

	stalled := newGate(t)
	earlier := unrestricting.start(s, s.service(at.stalled(s, build, stalled.hold)))
	receive(t, "stalled unrestrict", stalled.arrived)
	s.expectLinks(links{recorded: false, linked: false})

	later := restricting.start(s, s.service(build(s, provider)))
	s.awaitDoneOrWaiting(later)
	stalled.release()

	if got := receive(t, "unrestrict", earlier); got.err != nil {
		t.Fatalf("unrestrict: %v", got.err)
	}
	got := receive(t, "restrict", later)
	if got.err != nil {
		t.Fatalf("restrict: %v", got.err)
	}
	return s, got.token
}

func TestAStalledRequestLeavesALaterChangeInPlace(t *testing.T) {
	t.Parallel()
	for _, at := range stalls {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			s, token := stalledUnrestrictThenRestrict(t, at, fromTheRecord)
			s.expectLinks(restricted)
			expect(t, zedToken(token), s.reader, "view", refused, s.below)
		})
	}
}

func TestAStalledRequestThatAppliesItsRecordedChangeReopensTheDirectory(t *testing.T) {
	t.Parallel()
	for _, at := range stalls {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			s, _ := stalledUnrestrictThenRestrict(t, at, asRecorded)
			s.expectLinks(links{recorded: true, linked: true})
		})
	}
}
