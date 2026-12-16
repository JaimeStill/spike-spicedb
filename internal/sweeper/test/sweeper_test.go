package sweeper_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/sweeper"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type records struct {
	mu                 sync.Mutex
	files, directories []string
	more               int
	passes             []tree.SweepOptions
}

func (r *records) Sweep(ctx context.Context, opts tree.SweepOptions) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.passes = append(r.passes, opts)
	var errs []error
	remove := func(ids []string, clearing func(context.Context, string) error) []string {
		return slices.DeleteFunc(ids, func(id string) bool {
			err := clearing(ctx, id)
			if err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", id, err))
			}
			return err == nil
		})
	}
	r.files = remove(r.files, opts.ClearFile)
	r.directories = remove(r.directories, opts.ClearDirectory)
	r.more--
	return r.more > 0, errors.Join(errs...)
}

func (r *records) ran() []tree.SweepOptions {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.passes)
}

func (r *records) left() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(append(slices.Clone(r.files), r.directories...), " ")
}

type clearer struct {
	mu      sync.Mutex
	failing map[string]error
	hold    chan struct{}
	cleared []string
}

func (c *clearer) Clear(_ context.Context, item access.Resource) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleared = append(c.cleared, item.Type+" "+item.ID)
	if c.hold != nil {
		<-c.hold
	}
	return "cleared", c.failing[item.ID]
}

func (c *clearer) tried() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.cleared)
}

func (c *clearer) recover() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failing = nil
}

var policy = sweeper.Policy{Interval: 30 * time.Second, Batch: 100, Age: time.Minute, Shutdown: 7 * time.Second}

var groupPolicy = sweeper.Policy{Interval: 30 * time.Second, Batch: 100, Age: 5 * time.Second, Shutdown: 7 * time.Second}

func turn(claimed bool) sqltest.Response {
	return sqltest.Response{Columns: []string{"claimed"}, Rows: [][]driver.Value{{claimed}}}
}

func turns(passes int) []sqltest.Response {
	var responses []sqltest.Response
	for range passes {
		responses = append(responses, turn(true), turn(true))
	}
	return responses
}

type deleted struct {
	mu     sync.Mutex
	ids    []string
	passes []groups.SweepOptions
}

func (d *deleted) Sweep(ctx context.Context, opts groups.SweepOptions) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.passes = append(d.passes, opts)
	var errs []error
	d.ids = slices.DeleteFunc(d.ids, func(id string) bool {
		err := opts.Clear(ctx, id)
		errs = append(errs, err)
		return err == nil
	})
	return false, errors.Join(errs...)
}

func (d *deleted) left() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.ids, " ")
}

func (d *deleted) ran() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.passes)
}

func run(t *testing.T, log io.Writer, build func(*sql.DB, *slog.Logger) (*sweeper.Sweeper, error), responses ...sqltest.Response) *sweeper.Sweeper {
	t.Helper()
	pool, _ := sqltest.Open(t, responses...)
	s, err := build(pool, slog.New(slog.NewTextHandler(log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	return s
}

func start(t *testing.T, log io.Writer, r *records, c *clearer, responses ...sqltest.Response) *sweeper.Sweeper {
	t.Helper()
	return run(t, log, func(pool *sql.DB, logger *slog.Logger) (*sweeper.Sweeper, error) {
		return sweeper.New(sweeper.Dependencies{Pool: pool, Tree: r, Clearer: c, Logger: logger}, policy)
	}, responses...)
}

func startGroups(t *testing.T, log io.Writer, d *deleted, c *clearer, responses ...sqltest.Response) *sweeper.Sweeper {
	t.Helper()
	return run(t, log, func(pool *sql.DB, logger *slog.Logger) (*sweeper.Sweeper, error) {
		return sweeper.NewGroups(sweeper.GroupDependencies{Pool: pool, Groups: d, Clearer: c, Logger: logger}, groupPolicy)
	}, responses...)
}

func stop(t *testing.T, s *sweeper.Sweeper) {
	t.Helper()
	if err := s.Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown: %v", err)
	}
}

func TestAPassRunsAtStartWhenWokenAndAtEachInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &records{}
		s := start(t, t.Output(), r, &clearer{}, turns(4)...)
		for _, c := range []struct {
			after  string
			wait   func()
			passes int
		}{
			{"the start", func() {}, 1},
			{"just under an interval", func() { time.Sleep(policy.Interval - time.Second) }, 1},
			{"an interval", func() { time.Sleep(time.Second) }, 2},
			{"another interval", func() { time.Sleep(policy.Interval) }, 3},
			{"a nudge", s.Nudge, 4},
		} {
			c.wait()
			synctest.Wait()
			if len(r.ran()) != c.passes {
				t.Fatalf("%d passes after %s, want %d", len(r.ran()), c.after, c.passes)
			}
		}
		for _, p := range r.ran() {
			if p.Batch != policy.Batch || p.Age != policy.Age {
				t.Errorf("a pass of %d records aged %v, want %d aged %v", p.Batch, p.Age, policy.Batch, policy.Age)
			}
		}
		stop(t, s)
	})
}

func TestAPassThatLeavesMoreIsFollowedAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &records{more: 3}
		s := start(t, t.Output(), r, &clearer{}, turns(1)...)
		if len(r.ran()) != 3 {
			t.Errorf("%d passes, want 3 in one turn", len(r.ran()))
		}
		stop(t, s)
	})
}

func TestASweeperSkipsATurnAnotherHas(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &records{files: []string{"a"}}
		s := start(t, t.Output(), r, &clearer{}, turn(false), turn(true), turn(true))
		if len(r.ran()) != 0 {
			t.Errorf("%d passes without the turn, want none", len(r.ran()))
		}
		time.Sleep(policy.Interval)
		synctest.Wait()
		if len(r.ran()) != 1 || r.left() != "" {
			t.Errorf("%d passes, leaving %q, want one that leaves nothing", len(r.ran()), r.left())
		}
		stop(t, s)
	})
}

func TestARefusedItemStaysAndThePassGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		r := &records{files: []string{"a", "b", "c"}, directories: []string{"d", "e"}}
		c := &clearer{failing: map[string]error{"b": errors.New("b is refused"), "d": errors.New("d is refused")}}
		s := start(t, &log, r, c, turns(2)...)
		if want := []string{"file a", "file b", "file c", "directory d", "directory e"}; !slices.Equal(c.tried(), want) {
			t.Errorf("cleared %q, want %q", c.tried(), want)
		}
		if r.left() != "b d" {
			t.Errorf("the pass left %s, want b and d", r.left())
		}
		for _, part := range []string{"level=WARN", "b is refused", "d is refused"} {
			if !strings.Contains(log.String(), part) {
				t.Errorf("the log lacks %q: %s", part, log.String())
			}
		}
		c.recover()
		time.Sleep(policy.Interval)
		synctest.Wait()
		if r.left() != "" {
			t.Errorf("the next pass left %s", r.left())
		}
		stop(t, s)
	})
}

func TestAnEngineThatDoesNotAnswerEndsThePassUntilTheNextInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		r := &records{files: []string{"a", "b", "c", "e"}, directories: []string{"d"}, more: 2}
		c := &clearer{failing: map[string]error{"a": errors.New("a is refused"), "b": fmt.Errorf("b: %w", access.ErrUnavailable)}}
		s := start(t, &log, r, c, turns(2)...)
		if want := []string{"file a", "file b"}; !slices.Equal(c.tried(), want) {
			t.Errorf("cleared %q, want %q alone", c.tried(), want)
		}
		for _, part := range []string{"the pass ended early", "a is refused", "b: access: the engine did not answer"} {
			if !strings.Contains(log.String(), part) {
				t.Errorf("the log lacks %q: %s", part, log.String())
			}
		}
		if strings.Contains(log.String(), context.Canceled.Error()) {
			t.Errorf("the log blames the items the pass never tried: %s", log.String())
		}
		c.recover()
		time.Sleep(policy.Interval)
		synctest.Wait()
		if r.left() != "" {
			t.Errorf("the next pass left %s", r.left())
		}
		stop(t, s)
	})
}

func TestAShutdownLeavesTheItemsAfterTheOneInHand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		r := &records{files: []string{"a", "b"}, more: 3}
		c := &clearer{hold: make(chan struct{})}
		s := start(t, &log, r, c, turns(1)...)
		time.AfterFunc(2*time.Second, func() { close(c.hold) })
		began := time.Now()
		stop(t, s)
		if took := time.Since(began); took != 2*time.Second {
			t.Errorf("the shutdown took %v, want the 2 s of the clearing in hand", took)
		}
		if want := []string{"file a"}; !slices.Equal(c.tried(), want) || log.Len() != 0 {
			t.Errorf("cleared %q and logged %q, want %q and nothing", c.tried(), log.String(), want)
		}
	})
}

func TestAGroupPassRunsAtStartAtEachIntervalAndOnceANudgedDeleteIsOldEnough(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &deleted{}
		s := startGroups(t, t.Output(), d, &clearer{}, turns(4)...)
		for _, c := range []struct {
			after  string
			wait   func()
			passes int
		}{
			{"the start", func() {}, 1},
			{"a nudge and a second", func() { s.Nudge(); time.Sleep(time.Second) }, 1},
			{"another nudge and just under the first's age", func() { s.Nudge(); time.Sleep(groupPolicy.Age - 2*time.Second) }, 1},
			{"the first's age", func() { time.Sleep(time.Second) }, 2},
			{"the other's age", func() { time.Sleep(time.Second) }, 3},
			{"an interval", func() { time.Sleep(groupPolicy.Interval) }, 4},
		} {
			c.wait()
			synctest.Wait()
			if d.ran() != c.passes {
				t.Fatalf("%d passes after %s, want %d", d.ran(), c.after, c.passes)
			}
		}
		for _, p := range d.passes {
			if p.Batch != groupPolicy.Batch || p.Age != groupPolicy.Age {
				t.Errorf("a pass of %d groups aged %v, want %d aged %v", p.Batch, p.Age, groupPolicy.Batch, groupPolicy.Age)
			}
		}
		s.Nudge()
		stop(t, s)
		time.Sleep(groupPolicy.Age)
		synctest.Wait()
		if d.ran() != 4 {
			t.Errorf("%d passes, want none after the shutdown", d.ran())
		}
	})
}

func TestAGroupPassGoesPastARefusalAndEndsWhenNothingAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		d := &deleted{ids: []string{"a", "b", "c", "d"}}
		c := &clearer{failing: map[string]error{"a": errors.New("a is refused"), "c": fmt.Errorf("c: %w", access.ErrUnavailable)}}
		s := startGroups(t, &log, d, c, turns(2)...)
		if want := []string{"group a", "group b", "group c"}; !slices.Equal(c.tried(), want) || d.left() != "a c d" {
			t.Errorf("cleared %q and left %s, want %q and b gone", c.tried(), d.left(), want)
		}
		for _, part := range []string{"level=WARN", "the pass ended early", "a is refused", "c: access: the engine did not answer"} {
			if !strings.Contains(log.String(), part) {
				t.Errorf("the log lacks %q: %s", part, log.String())
			}
		}
		c.recover()
		time.Sleep(groupPolicy.Interval)
		synctest.Wait()
		if d.left() != "" {
			t.Errorf("the next pass left %s", d.left())
		}
		stop(t, s)
	})
}

func TestAShutdownLeavesTheGroupsAfterTheOneInHand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, c := &deleted{ids: []string{"a", "b"}}, &clearer{hold: make(chan struct{})}
		s := startGroups(t, t.Output(), d, c, turns(1)...)
		time.AfterFunc(2*time.Second, func() { close(c.hold) })
		began := time.Now()
		stop(t, s)
		if took := time.Since(began); took != 2*time.Second || !slices.Equal(c.tried(), []string{"group a"}) {
			t.Errorf("the shutdown took %v and cleared %q, want the 2 s of the clearing in hand", took, c.tried())
		}
	})
}

func TestAGroupsClearingThatHangsHoldsUpNoItemsPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stuck := &clearer{hold: make(chan struct{})}
		ofGroups := startGroups(t, t.Output(), &deleted{ids: []string{"a"}}, stuck, turns(1)...)
		r := &records{files: []string{"a"}}
		ofItems := start(t, t.Output(), r, &clearer{}, turns(1)...)
		if r.left() != "" {
			t.Errorf("the items' pass left %s while a group's clearing hung", r.left())
		}
		close(stuck.hold)
		stop(t, ofGroups)
		stop(t, ofItems)
	})
}

func dependencies(pool *sql.DB) sweeper.Dependencies {
	return sweeper.Dependencies{Pool: pool, Tree: &records{}, Clearer: &clearer{}, Logger: slog.New(slog.DiscardHandler)}
}

func groupDependencies(pool *sql.DB) sweeper.GroupDependencies {
	return sweeper.GroupDependencies{Pool: pool, Groups: &deleted{}, Clearer: &clearer{}, Logger: slog.New(slog.DiscardHandler)}
}

func TestAPoolTooSmallForAPassIsRefused(t *testing.T) {
	for _, c := range []struct {
		name  string
		build func(*sql.DB) (*sweeper.Sweeper, error)
		least int
	}{
		{"New", func(pool *sql.DB) (*sweeper.Sweeper, error) { return sweeper.New(dependencies(pool), policy) }, 3},
		{"NewGroups", func(pool *sql.DB) (*sweeper.Sweeper, error) {
			return sweeper.NewGroups(groupDependencies(pool), groupPolicy)
		}, 2},
	} {
		for open := range 5 {
			var want error
			if open > 0 && open < c.least {
				want = sweeper.ErrPool
			}
			pool, _ := sqltest.Open(t)
			pool.SetMaxOpenConns(open)
			if s, err := c.build(pool); !errors.Is(err, want) || (s == nil) != (want != nil) {
				t.Errorf("%s over a pool of %d: %v, %v, want %v", c.name, open, s, err, want)
			}
		}
	}
}

func expectPanic(t *testing.T, want string, build func()) {
	t.Helper()
	defer func() {
		t.Helper()
		if got := recover(); got != want {
			t.Errorf("recovered %v, want %q", got, want)
		}
	}()
	build()
}

func TestNew_PanicsOnAWiringMistake(t *testing.T) {
	pool, _ := sqltest.Open(t)
	for want, change := range map[string]func(*sweeper.Dependencies, *sweeper.Policy){
		"sweeper: New requires a Pool":                  func(d *sweeper.Dependencies, _ *sweeper.Policy) { d.Pool = nil },
		"sweeper: New requires a Tree":                  func(d *sweeper.Dependencies, _ *sweeper.Policy) { d.Tree = nil },
		"sweeper: New requires a Clearer":               func(d *sweeper.Dependencies, _ *sweeper.Policy) { d.Clearer = nil },
		"sweeper: New requires a Logger":                func(d *sweeper.Dependencies, _ *sweeper.Policy) { d.Logger = nil },
		"sweeper: New requires a Policy.Age above zero": func(_ *sweeper.Dependencies, p *sweeper.Policy) { p.Age = 0 },
	} {
		d, p := dependencies(pool), policy
		change(&d, &p)
		expectPanic(t, want, func() { _, _ = sweeper.New(d, p) })
	}
}

func TestNewGroups_PanicsOnAWiringMistake(t *testing.T) {
	pool, _ := sqltest.Open(t)
	for want, change := range map[string]func(*sweeper.GroupDependencies, *sweeper.Policy){
		"sweeper: NewGroups requires a Pool":                  func(d *sweeper.GroupDependencies, _ *sweeper.Policy) { d.Pool = nil },
		"sweeper: NewGroups requires Groups":                  func(d *sweeper.GroupDependencies, _ *sweeper.Policy) { d.Groups = nil },
		"sweeper: NewGroups requires a Clearer":               func(d *sweeper.GroupDependencies, _ *sweeper.Policy) { d.Clearer = nil },
		"sweeper: NewGroups requires a Logger":                func(d *sweeper.GroupDependencies, _ *sweeper.Policy) { d.Logger = nil },
		"sweeper: NewGroups requires a Policy.Age above zero": func(_ *sweeper.GroupDependencies, p *sweeper.Policy) { p.Age = 0 },
	} {
		d, p := groupDependencies(pool), groupPolicy
		change(&d, &p)
		expectPanic(t, want, func() { _, _ = sweeper.NewGroups(d, p) })
	}
}

func TestAPolicyThatIsNotPositiveIsRefused(t *testing.T) {
	pool, _ := sqltest.Open(t)
	for name, change := range map[string]func(*sweeper.Policy){
		"interval": func(p *sweeper.Policy) { p.Interval = 0 },
		"batch":    func(p *sweeper.Policy) { p.Batch = 0 },
		"shutdown": func(p *sweeper.Policy) { p.Shutdown = 0 },
	} {
		p, ofGroups := policy, groupPolicy
		change(&p)
		change(&ofGroups)
		if s, err := sweeper.New(dependencies(pool), p); err == nil || s != nil {
			t.Errorf("New with no %s: %v, %v, want an error", name, s, err)
		}
		if s, err := sweeper.NewGroups(groupDependencies(pool), ofGroups); err == nil || s != nil {
			t.Errorf("NewGroups with no %s: %v, %v, want an error", name, s, err)
		}
	}
}
