package service_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	coreconfig "github.com/standards-lab/go-core/config"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/graph/graphtest"
	"github.com/standards-lab/go-core/lifecycle"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
)

func config(t *testing.T) *settings.Service {
	t.Helper()
	cfg := &settings.Service{
		Database:        database.Config{Host: "127.0.0.1", Port: new(processtest.FreePort(t)), Name: "app", User: "app", Password: "app"},
		SpiceDBEndpoint: "127.0.0.1:1",
		SpiceDBKey:      "key",
		Lifecycle:       lifecycle.Config{ShutdownTimeout: coreconfig.Duration(20 * time.Second)},
		Server:          web.Config{Host: "127.0.0.1", Port: new(int)},
	}
	for _, finalize := range []func(string) error{
		cfg.Database.Finalize, cfg.Lifecycle.Finalize, cfg.Log.Finalize, cfg.Server.Finalize,
	} {
		if err := finalize(""); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

func build(t *testing.T, a *service.App) *graph.System {
	t.Helper()
	sys, err := a.Graph().Build(a.Roots()...)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return sys
}

func TestNodesAreNamedForTheirFields(t *testing.T) {
	graphtest.CheckNames(t, service.New(config(t), io.Discard).Nodes())
}

func TestTheServerStartsAfterEveryStep(t *testing.T) {
	a := service.New(config(t), io.Discard)
	sys, n := build(t, a), a.Nodes()
	for _, d := range sys.Dependencies() {
		if d.Ref != graph.Ref(n.Server) && sys.LayerOf(d.Ref) >= sys.LayerOf(n.Server) {
			t.Errorf("%s is not below the server:\n%s", d.Name, sys)
		}
	}
	for _, step := range []graph.Ref{n.Database, n.Tree, n.Statements, n.AccessProvider, n.DevelopmentCallers, n.Relay, n.Sweeper, n.GroupSweeper} {
		if !sys.Has(step) {
			t.Errorf("the service builds without %s", step.Name())
		}
	}
	if sys.LayerOf(n.Tree) >= sys.LayerOf(n.Statements) {
		t.Errorf("the statements are verified before the tree's migrations:\n%s", sys)
	}
	for _, store := range []graph.Ref{n.Database, n.Tree, n.Statements, n.AccessProvider} {
		for _, reactor := range []graph.Ref{n.Relay, n.Sweeper, n.GroupSweeper} {
			if sys.LayerOf(store) >= sys.LayerOf(reactor) {
				t.Errorf("%s outlives %s at shutdown:\n%s", reactor.Name(), store.Name(), sys)
			}
		}
	}
	if sys.LayerOf(n.Relay) != sys.LayerOf(n.Sweeper) || sys.LayerOf(n.Relay) != sys.LayerOf(n.GroupSweeper) {
		t.Errorf("the relay and the sweepers stop one after the other, so their times add up:\n%s", sys)
	}
	if dropped := sys.Dropped(); len(dropped) != 0 {
		t.Errorf("the graph drops %v", dropped)
	}
}

func TestStartupVerifiesEveryPackagesStatements(t *testing.T) {
	a := service.New(config(t), io.Discard)
	pool, recorder := sqltest.Open(t)
	a.Graph().Replace(a.Nodes().Database, func(s *graph.Scope) (*database.DB, error) {
		return database.New(pool, s.Use(a.Nodes().Config).Database), nil
	})
	statements := build(t, a).Get(a.Nodes().Statements)
	if err := statements.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	refusal := errors.New("refused")
	recorder.FailPrepare = func(string) error { return refusal }
	err := statements.Start(t.Context())
	if !errors.Is(err, refusal) {
		t.Fatalf("Start: %v, want %v", err, refusal)
	}
	for name, statement := range map[string]string{
		"the applier's lock":      "lock_item",
		"the lists' search":       "search",
		"the items' open file":    "open_file",
		"the access log's newest": "newest",
		"the groups' hold":        "hold",
		"the groups' delete":      "delete",
		"the groups' sweep":       "due",
	} {
		if !strings.Contains(err.Error(), statement+": refused") {
			t.Errorf("a database that refuses every statement doesn't refuse %s, %s:\n%v", name, statement, err)
		}
	}
}

func TestAStartupFailureNamesItsStep(t *testing.T) {
	var log, stderr bytes.Buffer
	if code := service.New(config(t), &log).Run(t.Context(), &stderr); code != 1 {
		t.Errorf("Run returned %d, want 1", code)
	}
	if got := log.String(); !regexp.MustCompile(`msg="service failed" error="startup: (database|access provider): `).MatchString(got) {
		t.Errorf("the log doesn't name the step that failed:\n%s", got)
	}
	if strings.Contains(log.String(), "server ready") {
		t.Errorf("the server listened:\n%s", log.String())
	}
}

func TestAShutdownTooShortForARequestAndAnEventRefusesToRun(t *testing.T) {
	for timeout, refused := range map[time.Duration]bool{19*time.Second - 1: true, 19 * time.Second: false} {
		t.Run(timeout.String(), func(t *testing.T) {
			cfg := config(t)
			cfg.Lifecycle = lifecycle.Config{ShutdownTimeout: coreconfig.Duration(timeout)}
			if err := cfg.Lifecycle.Finalize("SPIKE"); err != nil {
				t.Fatal(err)
			}
			var log, stderr bytes.Buffer
			if code := service.New(cfg, &log).Run(t.Context(), &stderr); code != 1 {
				t.Errorf("Run returned %d, want 1", code)
			}
			if got := strings.Contains(stderr.String(), "SPIKE_SHUTDOWN_TIMEOUT is "+timeout.String()+", but must be at least 19s"); got != refused {
				t.Errorf("refused %v, want %v; stderr:\n%s\nlog:\n%s", got, refused, stderr.String(), log.String())
			}
		})
	}
}

type reader struct {
	access.Reader
	deadlines []time.Time
}

func (*reader) Limits() access.Limits { return access.Limits{MaxSearch: 1} }

func (r *reader) Search(ctx context.Context, _ access.Freshness, _ access.Search) (access.Page, error) {
	deadline, _ := ctx.Deadline()
	r.deadlines = append(r.deadlines, deadline)
	return access.Page{}, context.DeadlineExceeded
}

func routed(t *testing.T, r *reader) http.Handler {
	t.Helper()
	a := service.New(config(t), io.Discard)
	a.Graph().Replace(a.Nodes().Authority, func(*graph.Scope) (*access.Authority, error) {
		return access.New(r), nil
	})
	return build(t, a).Get(a.Nodes().Router)
}

func get(t *testing.T, handler http.Handler, path, caller string) *httptest.ResponseRecorder {
	t.Helper()
	return send(t, handler, http.MethodGet, path, caller)
}

func send(t *testing.T, handler http.Handler, method, path, caller string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	if caller != "" {
		r.Header.Set(identity.Header, caller)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestEveryRouteButTheProbesNeedsACaller(t *testing.T) {
	handler := routed(t, &reader{})
	const id = "/01a2b3c4-0000-4000-8000-0000000000d1"
	for _, path := range []string{
		"/api/directories" + id, "/api/directories" + id + "/entries", "/api/directories" + id + "/access", "/api/files" + id, "/api/files" + id + "/access", "/api/files/malformed", "/api/shared", "/api/search",
		"/api/groups", "/api/groups" + id + "/members",
	} {
		if w := get(t, handler, path, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a caller: %d, want 401", path, w.Code)
		}
	}
	for _, operation := range []string{"/restrict", "/unrestrict", "/directories", "/files"} {
		if w := send(t, handler, http.MethodPost, "/api/directories"+id+operation, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("POST %s without a caller: %d, want 401", operation, w.Code)
		}
	}
	for _, path := range []string{"/api/directories" + id, "/api/files" + id} {
		for _, operation := range []string{"/grant", "/revoke"} {
			if w := send(t, handler, http.MethodPost, path+operation, ""); w.Code != http.StatusUnauthorized {
				t.Errorf("POST %s%s without a caller: %d, want 401", path, operation, w.Code)
			}
		}
	}
	for _, path := range []string{"/api/groups", "/api/groups" + id + "/rename", "/api/groups" + id + "/add", "/api/groups" + id + "/remove"} {
		if w := send(t, handler, http.MethodPost, path, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("POST %s without a caller: %d, want 401", path, w.Code)
		}
	}
	for _, path := range []string{"/api/directories" + id, "/api/files" + id, "/api/groups" + id} {
		if w := send(t, handler, http.MethodDelete, path, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("DELETE %s without a caller: %d, want 401", path, w.Code)
		}
	}
	for path, want := range map[string]int{web.HealthPath: http.StatusOK, web.ReadyPath: http.StatusServiceUnavailable} {
		if w := get(t, handler, path, ""); w.Code != want {
			t.Errorf("GET %s before startup, without a caller: %d, want %d", path, w.Code, want)
		}
	}
}

func TestARequestHasTenSeconds(t *testing.T) {
	r := &reader{}
	start := time.Now()
	w := get(t, routed(t, r), "/api/shared", "olivia")
	end := time.Now()
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("a request out of time: %d, want 503", w.Code)
	}
	limit := 10 * time.Second
	if len(r.deadlines) != 1 || r.deadlines[0].Before(start.Add(limit)) || r.deadlines[0].After(end.Add(limit)) {
		t.Errorf("the deadlines are %v, want one 10 s after the request began at %v", r.deadlines, start)
	}
}

func TestRunTwicePanics(t *testing.T) {
	a := service.New(config(t), io.Discard)
	a.Run(t.Context(), io.Discard)
	defer func() {
		if got := recover(); got != "service: Run called twice; an App runs once" {
			t.Errorf("recovered %v, want the second Run's refusal", got)
		}
	}()
	a.Run(t.Context(), io.Discard)
}
