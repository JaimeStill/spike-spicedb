//go:build integration

package integration_test

import (
	"context"
	"sync"
	"testing"
	"time"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
)

type recordedApplier struct {
	relationships *access.Relationships
	update        access.Update
}

func (a recordedApplier) Apply(ctx context.Context, _ accesspg.Change) (string, error) {
	return a.relationships.Write(ctx, access.Write{Updates: []access.Update{a.update}})
}

type appliers func(s *subject, writer access.Writer, operation access.Operation) changes.Applier

func fromTheRecord(s *subject, writer access.Writer, _ access.Operation) changes.Applier {
	return s.applier(writer)
}

func asRecorded(s *subject, writer access.Writer, operation access.Operation) changes.Applier {
	return recordedApplier{access.NewRelationships(writer), access.Update{Operation: operation, Relationship: s.inherited()}}
}

type stall struct {
	name    string
	stalled func(s *subject, build appliers, hold func() error) changes.Applier
}

var stalls = []stall{
	{"after its commit", func(s *subject, build appliers, hold func() error) changes.Applier {
		return hookedApplier{build(s, provider, access.Touch), hold}
	}},
	{"in its SpiceDB write", func(s *subject, build appliers, hold func() error) changes.Applier {
		return build(s, hookedWriter{provider, hold}, access.Touch)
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

func (s *subject) awaitDoneOrWaiting(done <-chan result) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), failsafe)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for len(done) == 0 && !s.waiting(ctx) {
		select {
		case <-tick.C:
		case <-ctx.Done():
			s.t.Fatalf("the later change neither finished nor waited for the directory within %v", failsafe)
		}
	}
}

func (s *subject) waiting(ctx context.Context) bool {
	s.t.Helper()
	rows, err := s.records.DB().QueryContext(ctx, `SELECT l.pid FROM pg_locks l JOIN pg_database d ON d.oid = l.database
		WHERE d.datname = current_database() AND l.locktype = 'advisory' AND NOT l.granted`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	waiting := rows.Next()
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	return waiting
}

func stalledUnrestrictThenRestrict(t *testing.T, at stall, build appliers) (*subject, string) {
	t.Helper()
	s := newSubject(t)
	id := s.below.ObjectId
	if _, err := s.service(s.applier(provider)).Restrict(t.Context(), id); err != nil {
		t.Fatal(err)
	}

	arrived, released := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	t.Cleanup(release)
	hold := func() error {
		arrived <- struct{}{}
		<-released
		return nil
	}
	earlier := start(t.Context(), s.service(at.stalled(s, build, hold)).Unrestrict, id)
	receive(t, "stalled unrestrict", arrived)
	s.expectLinks(links{recorded: false, linked: false})

	later := start(t.Context(), s.service(build(s, provider, access.Delete)).Restrict, id)
	s.awaitDoneOrWaiting(later)
	release()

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
