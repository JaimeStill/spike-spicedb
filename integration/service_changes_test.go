//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/go-web-sdk/webtest"

	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
)

func (s running) post(t *testing.T, caller, path string) *webtest.Response {
	t.Helper()
	return s.Post(t, path, nil, webtest.Header{Name: identity.Header, Value: caller})
}

func (s *servedTree) change(t *testing.T, caller, path, operation string) *webtest.Response {
	t.Helper()
	return s.post(t, caller, s.paths[path]+"/"+operation)
}

func (s *servedTree) eventsAbout(t *testing.T, id string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRowContext(t.Context(), `SELECT count(*) FROM messaging_outbox
		WHERE convert_from(data, 'UTF8')::jsonb #>> '{Item,ID}' = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (s *servedTree) restricted(t *testing.T, id string) bool {
	t.Helper()
	ids, err := s.records.Restricted(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return slices.Contains(ids, id)
}

func TestTheServiceRestrictsAndUnrestricts(t *testing.T) {
	t.Parallel()
	const done, ok, forbidden, missing = http.StatusNoContent, http.StatusOK, http.StatusForbidden, http.StatusNotFound
	s := serveTree(t, direct)
	expectOpen := func(t *testing.T, path string, want map[string]int) {
		t.Helper()
		for caller, status := range want {
			s.as(t, caller, s.paths[path]).Expect(t, status)
		}
	}
	s.paths["a missing directory"] = "/api/directories/" + newID()
	s.paths["a malformed id"] = "/api/directories/payroll"

	for _, operation := range []string{"restrict", "unrestrict"} {
		for _, c := range []struct {
			name, caller, path string
			want               int
		}{
			{"the root's viewer", s.viewer, "/projects", forbidden},
			{"the root's viewer", s.viewer, "/payroll", missing},
			{"the restricted directory's viewer", s.insider, "/projects", missing},
			{"the restricted directory's viewer", s.insider, "/payroll", forbidden},
			{"the restricted directory's viewer", s.insider, "/payroll/payslips", forbidden},
			{"a stranger", s.stranger, "/projects", missing},
			{"a stranger", s.stranger, "/payroll", missing},
			{"a stranger", s.stranger, "/", missing},
			{"the root's viewer", s.viewer, "/", forbidden},
			{"the root's owner", s.owner, "/", http.StatusBadRequest},
			{"the root's owner", s.owner, "a missing directory", missing},
			{"the root's owner", s.owner, "a malformed id", http.StatusBadRequest},
		} {
			t.Run(fmt.Sprintf("%s may not %s %s", c.name, operation, c.path), func(t *testing.T) {
				_ = s.change(t, c.caller, c.path, operation).Problem(t, c.want)
			})
		}
	}
	t.Run("a refusal records nothing", func(t *testing.T) {
		for path, restricted := range map[string]bool{"/": false, "/projects": false, "/payroll": true, "/payroll/payslips": false} {
			if n := s.eventsAbout(t, s.id(path)); n != 0 {
				t.Errorf("%s has %d events, want none", path, n)
			}
			if got := s.restricted(t, s.id(path)); got != restricted {
				t.Errorf("%s is recorded as restricted %v, want %v", path, got, restricted)
			}
		}
	})

	for _, c := range []struct {
		name       string
		path, file string
		readers    map[string]int
		closed     map[string]int
		start      string
	}{
		{
			name: "an inheriting directory", path: "/projects", file: "/projects/roadmap.md", start: "restrict",
			readers: map[string]int{s.viewer: ok, s.owner: ok, s.stranger: missing},
			closed:  map[string]int{s.viewer: missing, s.owner: forbidden, s.stranger: missing},
		},
		{
			name: "a restricted directory", path: "/payroll", file: "/payroll/payslips/december.md", start: "unrestrict",
			readers: map[string]int{s.viewer: ok, s.owner: ok, s.insider: ok, s.stranger: missing},
			closed:  map[string]int{s.viewer: missing, s.owner: forbidden, s.insider: ok, s.stranger: missing},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			version := func() any {
				var v int64
				if err := s.pool.QueryRowContext(t.Context(), "SELECT version FROM blobfs_directory WHERE id = $1", s.id(c.path)).Scan(&v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			before := version()
			other := map[string]string{"restrict": "unrestrict", "unrestrict": "restrict"}[c.start]
			for i, operation := range []string{other, c.start, c.start, other, other} {
				s.change(t, s.owner, c.path, operation).Expect(t, done)
				want := c.readers
				if operation == "restrict" {
					want = c.closed
				}
				expectOpen(t, c.path, want)
				expectOpen(t, c.file, want)
				if n := s.eventsAbout(t, s.id(c.path)); n != i+1 {
					t.Errorf("after %d changes, %d events", i+1, n)
				}
			}
			if after := version(); after != before {
				t.Errorf("the version went from %v to %v, want it unchanged", before, after)
			}
		})
	}
}

func TestTheServiceRecordsNothingWhenItCannotCheck(t *testing.T) {
	t.Parallel()
	var spice *processtest.Forwarder
	s := serveTree(t, func(endpoint string) string {
		spice = processtest.Forward(t, endpoint)
		return spice.Addr()
	})
	spice.Sever()
	for path, operation := range map[string]string{"/projects": "restrict", "/payroll": "unrestrict"} {
		before := s.restricted(t, s.id(path))
		p := s.change(t, s.owner, path, operation).Problem(t, http.StatusServiceUnavailable)
		if p.Type != web.ProblemTypeBlank || p.Extras["id"] != nil {
			t.Errorf("%s %s: %+v, want a problem of no type that names no item", operation, path, p)
		}
		if n := s.eventsAbout(t, s.id(path)); n != 0 || s.restricted(t, s.id(path)) != before {
			t.Errorf("%s %s left %d events and restricted %v, want none and %v", operation, path, n, !before, before)
		}
	}
}

func (s *servedTree) sendAsSpiceDBFails(t *testing.T, spice *processtest.Forwarder, path, what string, send func(requests running) *webtest.Response) web.Problem {
	t.Helper()
	blocking, err := s.pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocking.Rollback() }()
	if _, err := blocking.ExecContext(t.Context(), "SELECT 1 FROM blobfs_directory WHERE id = $1 FOR UPDATE", s.id(path)); err != nil {
		t.Fatal(err)
	}

	answered := make(chan *webtest.Response, 1)
	requests := running{Client: webtest.NewClient(s.base)}
	go func() { answered <- send(requests) }()
	processtest.WaitFor(t, "the checked "+what+" to wait for the directory", func() bool {
		return lockAwaited(t.Context(), t, s.pool)
	})
	spice.Sever()
	if err := blocking.Rollback(); err != nil {
		t.Fatal(err)
	}

	return receive(t, "answer to the "+what, answered).Problem(t, http.StatusServiceUnavailable)
}

func (s *servedTree) changeAsSpiceDBFails(t *testing.T, spice *processtest.Forwarder, path, operation string) {
	t.Helper()
	p := s.sendAsSpiceDBFails(t, spice, path, operation, func(requests running) *webtest.Response {
		return requests.post(t, s.owner, s.paths[path]+"/"+operation)
	})
	if p.Type != items.NotAppliedType || p.Extras["id"] != s.id(path) {
		t.Errorf("%s %s: %+v, want %s about %s", operation, path, p, items.NotAppliedType, s.id(path))
	}
	if n := s.eventsAbout(t, s.id(path)); n != 1 || s.restricted(t, s.id(path)) != (operation == "restrict") {
		t.Errorf("%s %s left %d events, and the record doesn't hold the change", operation, path, n)
	}
}

func TestTheServicesRelayAppliesAChangeSpiceDBMissed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		operation, path string
		before, after   int
	}{
		{"restrict", "/projects", http.StatusOK, http.StatusNotFound},
		{"unrestrict", "/payroll", http.StatusNotFound, http.StatusOK},
	} {
		t.Run(c.operation, func(t *testing.T) {
			t.Parallel()
			var spice *processtest.Forwarder
			s := serveTree(t, func(endpoint string) string {
				spice = processtest.Forward(t, endpoint)
				return spice.Addr()
			})
			s.changeAsSpiceDBFails(t, spice, c.path, c.operation)
			spice.Restore(t)
			var first int
			processtest.WaitFor(t, "a check to be answered once SpiceDB is back", func() bool {
				first = s.as(t, s.viewer, s.paths[c.path]).Status
				return first != http.StatusServiceUnavailable
			})
			if first != c.before {
				t.Errorf("before the relay applied the %s, the reader above got %d, want %d", c.operation, first, c.before)
			}
			processtest.WaitFor(t, "the relay to apply the "+c.operation, func() bool {
				return s.as(t, s.viewer, s.paths[c.path]).Status == c.after
			})
		})
	}
}

func launchService(t *testing.T, stores settings.Settings, variables ...string) (*processtest.Process, running) {
	t.Helper()
	port := processtest.FreePort(t)
	p := processtest.Launch(t, append(slices.Clone(variables),
		"SPIKE_DATABASE_NAME="+stores.Database.Name,
		"SPICEDB_ENDPOINT="+stores.SpiceDBEndpoint,
		"SPIKE_SERVER_HOST=127.0.0.1",
		fmt.Sprintf("SPIKE_SERVER_PORT=%d", port),
		settings.AllowDevelopmentCallers+"=true")...)
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	p.Await(t, "the service to answer its liveness probe", func() bool { return webtest.Live(base) })
	client := webtest.NewClient(base)
	client.Get(t, web.ReadyPath).Expect(t, http.StatusOK)
	return p, running{Client: client, base: base}
}

func (s *servedTree) unclaimedEvents(ctx context.Context, t *testing.T) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRowContext(ctx, `WITH unclaimed AS (
		SELECT seq FROM messaging_outbox WHERE published_at IS NULL FOR UPDATE SKIP LOCKED
	) SELECT count(*) FROM unclaimed`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (s *servedTree) unpublishedEvents(t *testing.T) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRowContext(t.Context(), "SELECT count(*) FROM messaging_outbox WHERE published_at IS NULL").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheServiceStopsOnceItsRelayAppliesTheEventInHand(t *testing.T) {
	t.Parallel()
	stores, pool := createDatabase(t)
	spice := processtest.Forward(t, stores.SpiceDBEndpoint)
	stores.SpiceDBEndpoint = spice.Addr()
	process, over := launchService(t, stores)
	s := plantTree(t, over, pool)

	s.changeAsSpiceDBFails(t, spice, "/projects", "restrict")
	spice.Restore(t)
	process.Await(t, "the relay to hold the restrict's event", func() bool {
		return s.unclaimedEvents(t.Context(), t) == 0
	})
	if n := s.unpublishedEvents(t); n != 1 {
		t.Fatalf("%d events are unpublished as the service is told to stop, want the one in hand", n)
	}
	reader, projects := party{"the root's viewer", user(s.viewer)}, directory(s.id("/projects"))
	expect(t, write(t, relate(directory(blobfs.RootID), "viewer", user(newID()))), reader, "view", allowed, projects)

	if code := process.Stop(t); code != 0 {
		t.Errorf("the service exited %d:\n%s", code, process.Output())
	}
	if n := s.unpublishedEvents(t); n != 0 {
		t.Errorf("%d events are unpublished after the stop, want none:\n%s", n, process.Output())
	}
	expect(t, write(t, relate(directory(blobfs.RootID), "viewer", user(newID()))), reader, "view", refused, projects)
}
