//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/config"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/lifecycle"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/go-web-sdk/webtest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type serviceLog struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *serviceLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *serviceLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func serviceSettings(t *testing.T, stores settings.Settings) *settings.Service {
	t.Helper()
	cfg := &settings.Service{
		Settings:  stores,
		Lifecycle: lifecycle.Config{ShutdownTimeout: config.Duration(20 * time.Second)},
		Server:    web.Config{Host: "127.0.0.1", Port: new(processtest.FreePort(t))},
	}
	for _, finalize := range []func(string) error{cfg.Lifecycle.Finalize, cfg.Log.Finalize, cfg.Server.Finalize} {
		if err := finalize(""); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

type running struct {
	*webtest.Client
	base string
	log  *serviceLog
}

func startService(t *testing.T, stores settings.Settings, substitutes ...func(*service.App)) running {
	t.Helper()
	over, _ := startStoppable(t, stores, substitutes...)
	return over
}

func startStoppable(t *testing.T, stores settings.Settings, substitutes ...func(*service.App)) (over running, stop func()) {
	t.Helper()
	cfg := serviceSettings(t, stores)
	log := &serviceLog{}
	ctx, interrupt := context.WithCancel(context.Background())
	exited := make(chan int, 1)
	app := service.New(cfg, log)
	for _, substitute := range substitutes {
		substitute(app)
	}
	go func() { exited <- app.Run(ctx, log) }()
	stop = sync.OnceFunc(func() {
		interrupt()
		select {
		case code := <-exited:
			if code != 0 {
				t.Errorf("the service exited %d:\n%s", code, log)
			}
		case <-time.After(failsafe):
			t.Errorf("the service never stopped:\n%s", log)
		}
	})
	t.Cleanup(stop)
	base := "http://" + cfg.Server.Addr()
	processtest.WaitFor(t, "the service to answer its liveness probe", func() bool { return webtest.Live(base) })
	client := webtest.NewClient(base)
	client.Get(t, web.ReadyPath).Expect(t, http.StatusOK)
	return running{client, base, log}, stop
}

func calledBy(caller string) webtest.Header {
	return webtest.Header{Name: identity.Header, Value: caller}
}

func (s running) as(t *testing.T, caller, path string) *webtest.Response {
	t.Helper()
	return s.Get(t, path, calledBy(caller))
}

func directoryResource(id string) access.Resource {
	return access.Resource{Type: "directory", ID: id}
}

func userSubject(id string) access.Subject {
	return access.Subject{Type: "user", ID: id}
}

type servedTree struct {
	running
	pool          *sql.DB
	records       *tree.Service
	relationships *access.Relationships
	paths         map[string]string

	owner, viewer, insider, fileReader, stranger string
}

func (s *servedTree) grant(t *testing.T, operation access.Operation, resource access.Resource, relation string, subject access.Subject) {
	t.Helper()
	if _, err := s.relationships.Write(t.Context(), access.Write{Updates: []access.Update{{
		Operation:    operation,
		Relationship: access.Relationship{Resource: resource, Relation: relation, Subject: subject},
	}}}); err != nil {
		t.Fatal(err)
	}
}

func (s *servedTree) addDirectory(t *testing.T, path, name string, above access.Resource, restrict bool) access.Resource {
	t.Helper()
	row, err := s.records.EnsureDirectory(t.Context(), above.ID, name)
	if err != nil {
		t.Fatal(err)
	}
	added, link := directoryResource(row.ID), access.Subject{Type: "directory", ID: above.ID}
	s.grant(t, access.Touch, added, "parent", link)
	if restrict {
		if err := s.records.Restrict(t.Context(), s.records.DB(), row.ID); err != nil {
			t.Fatal(err)
		}
	} else {
		s.grant(t, access.Touch, added, "access_parent", link)
	}
	s.paths[path] = aDirectory.path(row.ID)
	return added
}

func serveTree(t *testing.T, substitutes ...func(*service.App)) *servedTree {
	t.Helper()
	stores, pool := createDatabase(t)
	return plantTree(t, startService(t, stores, substitutes...), pool)
}

func serveTreeThroughForwarder(t *testing.T) (*servedTree, *processtest.Forwarder) {
	t.Helper()
	s, spice, _ := serveStoresThroughForwarder(t)
	return s, spice
}

func serveStoresThroughForwarder(t *testing.T) (*servedTree, *processtest.Forwarder, settings.Settings) {
	t.Helper()
	stores, pool := createDatabase(t)
	spice := processtest.Forward(t, stores.SpiceDBEndpoint)
	stores.SpiceDBEndpoint = spice.Addr()
	return plantTree(t, startService(t, stores), pool), spice, stores
}

func plantTree(t *testing.T, over running, pool *sql.DB) *servedTree {
	t.Helper()
	records, err := tree.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	s := &servedTree{
		running:       over,
		pool:          pool,
		records:       records,
		relationships: access.NewRelationships(provider),
		paths:         map[string]string{},
		owner:         newID(), viewer: newID(), insider: newID(), fileReader: newID(), stranger: newID(),
	}
	root := directoryResource(blobfs.RootID)
	addFile := func(path, name string, above access.Resource) access.Resource {
		row, err := records.EnsureFile(t.Context(), newID(), above.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		added := access.Resource{Type: "file", ID: row.ID}
		s.grant(t, access.Touch, added, "parent", access.Subject{Type: "directory", ID: above.ID})
		s.paths[path] = aFile.path(row.ID)
		return added
	}
	s.paths["/"] = aDirectory.path(blobfs.RootID)
	projects := s.addDirectory(t, "/projects", "projects", root, false)
	addFile("/projects/roadmap.md", "roadmap.md", projects)
	payroll := s.addDirectory(t, "/payroll", "payroll", root, true)
	salaries := addFile("/payroll/salaries.md", "salaries.md", payroll)
	payslips := s.addDirectory(t, "/payroll/payslips", "payslips", payroll, false)
	addFile("/payroll/payslips/december.md", "december.md", payslips)

	s.grant(t, access.Touch, root, "owner", userSubject(s.owner))
	s.grant(t, access.Touch, root, "viewer", userSubject(s.viewer))
	s.grant(t, access.Touch, payroll, "viewer", userSubject(s.insider))
	s.grant(t, access.Touch, salaries, "viewer", userSubject(s.fileReader))
	return s
}

func (s *servedTree) id(path string) string {
	return s.paths[path][strings.LastIndex(s.paths[path], "/")+1:]
}

func (s *servedTree) entry(path, name, kind string, nameOnly bool) map[string]any {
	return map[string]any{"id": s.id(path), "name": name, "kind": kind, "name_only": nameOnly}
}

func (s running) concurrently(send func(requests running) *webtest.Response) <-chan *webtest.Response {
	answered, requests := make(chan *webtest.Response, 1), running{Client: webtest.NewClient(s.base)}
	go func() { answered <- send(requests) }()
	return answered
}

type page struct {
	Items []map[string]any
	Total int
	More  bool
	Next  string
}

type cursorPage[T any] struct {
	Items []T
	Size  int
	Total *int
	More  bool
	Next  string
}

func readPage[T any](t *testing.T, s running, caller, path string, size int, cursor string) cursorPage[T] {
	t.Helper()
	path = fmt.Sprintf("%s?size=%d&cursor=%s", path, size, url.QueryEscape(cursor))
	got := webtest.Decode[cursorPage[T]](t, s.as(t, caller, path), http.StatusOK)
	if len(got.Items) > size || got.Size != size || got.More != (got.Next != "") || got.More && len(got.Items) != size {
		t.Fatalf("GET %s: %+v", path, got)
	}
	return got
}

func readList[T any](t *testing.T, s running, caller, path string, size int) (all []T, total *int) {
	t.Helper()
	for cursor, more := "", true; more; {
		page := readPage[T](t, s, caller, path, size, cursor)
		all, total, cursor, more = append(all, page.Items...), page.Total, page.Next, page.More
	}
	return all, total
}

func substituteWriter(over func(access.Writer) access.Writer) func(*service.App) {
	return func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Relationships, func(s *graph.Scope) (*access.Relationships, error) {
			return access.NewRelationships(over(s.Use(n.AccessProvider))), nil
		})
	}
}

func expectLists(t *testing.T, what string, read func() (matched bool, got string)) {
	t.Helper()
	deadline := time.Now().Add(failsafe)
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		matched, got := read()
		if matched {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %s", what, got)
		}
		<-poll.C
	}
}

func expectPage(t *testing.T, s *servedTree, caller, path string, want ...map[string]any) {
	t.Helper()
	expectLists(t, "GET "+path, func() (bool, string) {
		got := webtest.Decode[page](t, s.as(t, caller, path), http.StatusOK)
		matched := len(got.Items) == len(want) && got.Total == len(want) && !got.More &&
			(len(want) == 0 || reflect.DeepEqual(got.Items, want))
		return matched, fmt.Sprintf("%+v\nwant the entries %v", got, want)
	})
}

func TestTheServiceOpensAndListsWhatEachCallerMay(t *testing.T) {
	s := serveTree(t)
	for _, want := range []string{"level=WARN", "callers are not authenticated"} {
		if !strings.Contains(s.log.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, s.log)
		}
	}

	const ok, forbidden, missing = http.StatusOK, http.StatusForbidden, http.StatusNotFound
	items := []string{"/", "/projects", "/projects/roadmap.md", "/payroll", "/payroll/salaries.md", "/payroll/payslips", "/payroll/payslips/december.md"}
	for _, c := range []struct {
		name, caller string
		want         []int
	}{
		{"the root's owner", s.owner, []int{ok, ok, ok, forbidden, forbidden, forbidden, forbidden}},
		{"the root's viewer", s.viewer, []int{ok, ok, ok, missing, missing, missing, missing}},
		{"the restricted directory's viewer", s.insider, []int{missing, missing, missing, ok, ok, ok, ok}},
		{"one file's viewer", s.fileReader, []int{missing, missing, missing, missing, ok, missing, missing}},
		{"a stranger", s.stranger, []int{missing, missing, missing, missing, missing, missing, missing}},
	} {
		for i, path := range items {
			t.Run(fmt.Sprintf("%s opens %s", c.name, path), func(t *testing.T) {
				s.as(t, c.caller, s.paths[path]).Expect(t, c.want[i])
				if strings.HasPrefix(s.paths[path], "/api/directories/") {
					s.as(t, c.caller, s.paths[path]+"/entries").Expect(t, c.want[i])
				}
			})
		}
	}

	t.Run("the records", func(t *testing.T) {
		for path, want := range map[string]map[string]any{
			"/":                    {"id": blobfs.RootID, "parent_id": nil, "name": "/", "version": 1.0, "restricted": false},
			"/payroll":             {"id": s.id("/payroll"), "parent_id": blobfs.RootID, "name": "payroll", "version": 1.0, "restricted": true},
			"/payroll/payslips":    {"id": s.id("/payroll/payslips"), "parent_id": s.id("/payroll"), "name": "payslips", "version": 1.0, "restricted": false},
			"/payroll/salaries.md": {"id": s.id("/payroll/salaries.md"), "parent_id": s.id("/payroll"), "name": "salaries.md", "type": "text/plain", "size": float64(len("salaries.md"))},
		} {
			caller := s.insider
			if path == "/" {
				caller = s.viewer
			}
			response := s.as(t, caller, s.paths[path])
			got := webtest.Decode[map[string]any](t, response, ok)
			if etag := fmt.Sprintf(`"%v"`, got["version"]); response.Header.Get("ETag") != etag {
				t.Errorf("%s: ETag %s, want %s", path, response.Header.Get("ETag"), etag)
			}
			if _, named := want["version"]; !named {
				if got["version"] == nil {
					t.Errorf("%s has no version", path)
				}
				delete(got, "version")
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %v, want %v", path, got, want)
			}
		}
	})

	root, projects := s.entry("/", "/", "directory", false), s.entry("/projects", "projects", "directory", false)
	roadmap := s.entry("/projects/roadmap.md", "roadmap.md", "file", false)
	payroll, named := s.entry("/payroll", "payroll", "directory", false), s.entry("/payroll", "payroll", "directory", true)
	salaries := s.entry("/payroll/salaries.md", "salaries.md", "file", false)
	payslips := s.entry("/payroll/payslips", "payslips", "directory", false)
	december := s.entry("/payroll/payslips/december.md", "december.md", "file", false)
	for _, c := range []struct {
		name, caller, path string
		want               []map[string]any
	}{
		{"the root's owner", s.owner, s.paths["/"] + "/entries", []map[string]any{named, projects}},
		{"the root's viewer", s.viewer, s.paths["/"] + "/entries", []map[string]any{projects}},
		{"the restricted directory's viewer", s.insider, s.paths["/payroll"] + "/entries", []map[string]any{payslips, salaries}},
		{"the root's owner", s.owner, "/api/shared", []map[string]any{root}},
		{"the restricted directory's viewer", s.insider, "/api/shared", []map[string]any{payroll}},
		{"one file's viewer", s.fileReader, "/api/shared", []map[string]any{salaries}},
		{"a stranger", s.stranger, "/api/shared", nil},
		{"the root's owner", s.owner, "/api/search", []map[string]any{root, named, projects, roadmap}},
		{"the root's viewer", s.viewer, "/api/search", []map[string]any{root, projects, roadmap}},
		{"the restricted directory's viewer", s.insider, "/api/search?q=PAY", []map[string]any{payroll, payslips}},
		{"the restricted directory's viewer", s.insider, "/api/search?q=.md", []map[string]any{december, salaries}},
		{"a stranger", s.stranger, "/api/search", nil},
	} {
		t.Run(c.name+" lists "+c.path, func(t *testing.T) { expectPage(t, s, c.caller, c.path, c.want...) })
	}

	t.Run("a cursor walks a list and no other", func(t *testing.T) {
		path, want := s.paths["/"]+"/entries?size=1", []map[string]any{named, projects}
		var first, second page
		expectLists(t, "the walk of "+path, func() (bool, string) {
			first = webtest.Decode[page](t, s.as(t, s.owner, path), ok)
			second = webtest.Decode[page](t, s.as(t, s.owner, path+"&cursor="+first.Next), ok)
			matched := first.More && !second.More && first.Total == 2 && second.Total == 2 &&
				reflect.DeepEqual(append(first.Items, second.Items...), want)
			return matched, fmt.Sprintf("the pages are\n%+v\n%+v\nwant %v", first, second, want)
		})
		_ = s.as(t, s.owner, s.paths["/projects"]+"/entries?cursor="+first.Next).Problem(t, http.StatusBadRequest)
	})
}

func TestTheServiceSeesARevokeAtOnce(t *testing.T) {
	s := serveTree(t)
	roadmap := access.Resource{Type: "file", ID: s.id("/projects/roadmap.md")}
	for range 5 {
		s.grant(t, access.Touch, roadmap, "viewer", userSubject(s.stranger))
		s.as(t, s.stranger, s.paths["/projects/roadmap.md"]).Expect(t, http.StatusOK)
		s.grant(t, access.Delete, roadmap, "viewer", userSubject(s.stranger))
		s.as(t, s.stranger, s.paths["/projects/roadmap.md"]).Expect(t, http.StatusNotFound)
	}
}

func TestTheServiceFindsNoItemThatIsMissingPendingOrBeingDeleted(t *testing.T) {
	s := serveTree(t)
	set := func(statement, path string) {
		if _, err := s.pool.ExecContext(t.Context(), statement, s.id(path)); err != nil {
			t.Fatal(err)
		}
	}
	s.paths["a missing directory"] = aDirectory.path(newID())
	s.paths["a missing file"] = aFile.path(newID())
	for _, c := range []struct{ name, path, statement string }{
		{"a missing directory", "a missing directory", ""},
		{"a missing file", "a missing file", ""},
		{"a pending file", "/projects/roadmap.md", "UPDATE blobfs_file SET status = 'pending' WHERE id = $1"},
		{"a file being deleted", "/projects/roadmap.md", "UPDATE blobfs_file SET status = 'deleting' WHERE id = $1"},
		{"a directory being deleted", "/projects", "UPDATE blobfs_directory SET status = 'deleting' WHERE id = $1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.statement != "" {
				set(c.statement, c.path)
			}
			_ = s.as(t, s.owner, s.paths[c.path]).Problem(t, http.StatusNotFound)
			if strings.HasPrefix(s.paths[c.path], "/api/directories/") {
				_ = s.as(t, s.owner, s.paths[c.path]+"/entries").Problem(t, http.StatusNotFound)
			}
		})
	}
}

func TestTheServiceIsUnavailableWhileSpiceDBIs(t *testing.T) {
	s, spice := serveTreeThroughForwarder(t)
	s.as(t, s.owner, s.paths["/projects"]).Expect(t, http.StatusOK)
	spice.Sever()
	for _, path := range []string{
		s.paths["/projects"], s.paths["/projects"] + "/entries", s.paths["/projects"] + "/access", s.paths["/projects/roadmap.md"], s.paths["/payroll"], "/api/shared", "/api/search",
	} {
		_ = s.as(t, s.owner, path).Problem(t, http.StatusServiceUnavailable)
	}
	s.Get(t, web.HealthPath).Expect(t, http.StatusOK)
	spice.Restore(t)
	processtest.WaitFor(t, "a check to succeed once SpiceDB is back", func() bool {
		return s.as(t, s.owner, s.paths["/projects"]).Status == http.StatusOK
	})
}

func TestAFailedStepStopsTheServiceBeforeItListens(t *testing.T) {
	for name, c := range map[string]struct {
		breaks func(t *testing.T, stores *settings.Settings, pool *sql.DB)
		want   string
	}{
		"PostgreSQL unreachable": {func(t *testing.T, stores *settings.Settings, _ *sql.DB) {
			stores.Database.Port = new(processtest.FreePort(t))
		}, "startup: database: "},
		"SpiceDB unreachable": {func(t *testing.T, stores *settings.Settings, _ *sql.DB) {
			stores.SpiceDBEndpoint = fmt.Sprintf("127.0.0.1:%d", processtest.FreePort(t))
		}, "startup: access provider: spicedb: write schema: "},
		"a migration refused": {func(t *testing.T, _ *settings.Settings, pool *sql.DB) {
			if _, err := pool.ExecContext(t.Context(), "CREATE TABLE spike_restricted_directory (id int)"); err != nil {
				t.Fatal(err)
			}
		}, "startup: tree: tree: migrate: "},
	} {
		t.Run(name, func(t *testing.T) {
			stores, pool := createDatabase(t)
			c.breaks(t, &stores, pool)
			var log serviceLog
			ctx, cancel := context.WithTimeout(t.Context(), failsafe)
			defer cancel()
			if code := service.New(serviceSettings(t, stores), &log).Run(ctx, &log); code != 1 {
				t.Errorf("Run returned %d, want 1", code)
			}
			if got := log.String(); !strings.Contains(got, c.want) || strings.Contains(got, "server ready") {
				t.Errorf("the log lacks %q, or says the server listened:\n%s", c.want, got)
			}
		})
	}
}
