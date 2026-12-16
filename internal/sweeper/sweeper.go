package sweeper

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/standards-lab/go-core/reactor"
	"github.com/standards-lab/go-database/sweep"
	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	treeConnections  = 3
	groupConnections = 2
)

// Tree is the record of the tree in PostgreSQL, as package tree's Service
// keeps it.
type Tree interface {
	// Sweep runs one pass that finishes deletes as opts says, and reports
	// whether another can do more.
	Sweep(ctx context.Context, opts tree.SweepOptions) (more bool, err error)
}

// Groups is the record of the deleted groups in PostgreSQL, as package groups'
// Service keeps it.
type Groups interface {
	// Sweep runs one pass that finishes deletes as opts says, and reports
	// whether another can do more.
	Sweep(ctx context.Context, opts groups.SweepOptions) (more bool, err error)
}

// Clearer removes every relationship that names an item or a group, as
// go-access/postgres's Applier does. An error that matches
// access.ErrUnavailable means that no other item could be cleared now either.
type Clearer interface {
	Clear(ctx context.Context, item access.Resource) (string, error)
}

// Dependencies is what [New] builds a [Sweeper] from. Every field is required.
type Dependencies struct {
	// Pool reaches the PostgreSQL of Tree, where sweepers take turns.
	Pool *sql.DB

	// Tree holds the deletes to finish.
	Tree Tree

	// Clearer clears each item before its row goes.
	Clearer Clearer

	// Logger receives each pass's failures, as one warning.
	Logger *slog.Logger
}

// GroupDependencies is what [NewGroups] builds a [Sweeper] from. Every field is
// required.
type GroupDependencies struct {
	// Pool reaches the PostgreSQL of Groups, where sweepers take turns.
	Pool *sql.DB

	// Groups holds the deletes to finish.
	Groups Groups

	// Clearer clears each group before it is forgotten.
	Clearer Clearer

	// Logger receives each pass's failures, as one warning.
	Logger *slog.Logger
}

// Policy is how a [Sweeper] runs. Every field is required.
type Policy struct {
	// Interval is how long after a pass the next one starts.
	Interval time.Duration

	// Batch is the most rows one pass removes. A pass that leaves more is
	// followed by another at once.
	Batch int

	// Age is how old a delete must be. For [New] it is tree.SweepOptions.Age,
	// which covers a file outside a directory being deleted and nothing else. For
	// [NewGroups] it is groups.SweepOptions.Age, and covers every group.
	Age time.Duration

	// Shutdown is the time Shutdown has. A pass that a shutdown didn't stop by
	// half of it is cancelled.
	Shutdown time.Duration
}

// Sweeper runs the passes over the items or over the groups. One that fails to
// clear an item or a group leaves it for a later pass and goes on, but one the
// access engine doesn't answer ends there. A shutdown ends a pass once the
// clearing in hand returns. Whatever a pass leaves, the next one finds. Sweepers
// of the two kinds run side by side, and neither waits for the other.
type Sweeper struct {
	*sweep.Sweeper
	name  string
	delay time.Duration
}

// New returns the Sweeper that finishes the deletes of d.Tree's directories and
// files, as p says. It performs no I/O.
//
// New returns [ErrPool] when d.Pool allows fewer than three open connections: a
// pass holds one for its turn and one for the directory it removes, while the
// Clearer takes a third. Three are the minimum for one sweeper alone, and
// whatever else runs over the same pool needs its own. It returns an error for
// an Interval, a Batch, or a Shutdown that isn't positive. New panics when a
// field of d is nil, or p.Age isn't positive.
func New(d Dependencies, p Policy) (*Sweeper, error) {
	switch {
	case d.Pool == nil:
		panic("sweeper: New requires a Pool")
	case d.Tree == nil:
		panic("sweeper: New requires a Tree")
	case d.Clearer == nil:
		panic("sweeper: New requires a Clearer")
	case d.Logger == nil:
		panic("sweeper: New requires a Logger")
	case p.Age <= 0:
		panic("sweeper: New requires a Policy.Age above zero")
	}
	return task{
		name: "tree", connections: treeConnections, pool: d.Pool, logger: d.Logger,
		reclaimer: reclaimer{d.Clearer, func(ctx context.Context, budget int, clearing clearerOf) (bool, error) {
			return d.Tree.Sweep(ctx, tree.SweepOptions{
				Batch:          budget,
				Age:            p.Age,
				ClearFile:      clearing("file"),
				ClearDirectory: clearing("directory"),
			})
		}},
	}.sweeper(p)
}

// NewGroups returns the Sweeper that clears each of d.Groups' deleted groups
// again and forgets it, as p says. It performs no I/O.
//
// Its Nudge wakes it p.Age later, when a group deleted just before the Nudge is
// old enough for a pass to take. Two open connections are the minimum, one for
// the pass's turn and one for the Clearer. Its errors and panics are otherwise
// [New]'s.
func NewGroups(d GroupDependencies, p Policy) (*Sweeper, error) {
	switch {
	case d.Pool == nil:
		panic("sweeper: NewGroups requires a Pool")
	case d.Groups == nil:
		panic("sweeper: NewGroups requires Groups")
	case d.Clearer == nil:
		panic("sweeper: NewGroups requires a Clearer")
	case d.Logger == nil:
		panic("sweeper: NewGroups requires a Logger")
	case p.Age <= 0:
		panic("sweeper: NewGroups requires a Policy.Age above zero")
	}
	return task{
		name: "groups", connections: groupConnections, pool: d.Pool, logger: d.Logger, delay: p.Age,
		reclaimer: reclaimer{d.Clearer, func(ctx context.Context, budget int, clearing clearerOf) (bool, error) {
			return d.Groups.Sweep(ctx, groups.SweepOptions{Batch: budget, Age: p.Age, Clear: clearing("group")})
		}},
	}.sweeper(p)
}

type task struct {
	name        string
	connections int
	pool        *sql.DB
	logger      *slog.Logger
	delay       time.Duration
	reclaimer   reclaimer
}

func (k task) sweeper(p Policy) (*Sweeper, error) {
	if most := k.pool.Stats().MaxOpenConnections; most > 0 && most < k.connections {
		return nil, fmt.Errorf("%w: it allows %d, and the %s need %d", ErrPool, most, k.name, k.connections)
	}
	s, err := sweep.New(sqlate.Wrap(k.pool, sqlatepg.Dialect{}), []sweep.Registration{{
		Name:      k.name,
		Reclaimer: k.reclaimer,
		Policy:    sweep.Policy{Interval: p.Interval, Budget: p.Batch},
	}}, p.Shutdown, k.logger, sweep.Options{})
	if err != nil {
		return nil, fmt.Errorf("sweeper: %w", err)
	}
	return &Sweeper{Sweeper: s, name: k.name, delay: k.delay}, nil
}

// Nudge wakes the Sweeper for a pass as soon as it is free, or, for one
// [NewGroups] built, as soon as it is free once Policy.Age has passed. It never
// blocks, and nudges that come due before that pass starts share it. One that
// comes due after a shutdown does nothing.
func (s *Sweeper) Nudge() {
	if s.delay == 0 {
		s.Sweeper.Nudge(s.name)
		return
	}
	time.AfterFunc(s.delay, func() { s.Sweeper.Nudge(s.name) })
}

type clearerOf func(itemType string) func(ctx context.Context, id string) error

type reclaimer struct {
	clearer Clearer
	sweep   func(ctx context.Context, budget int, clearing clearerOf) (more bool, err error)
}

func (r reclaimer) Pass(ctx context.Context, budget int) (bool, error) {
	running, cancel := context.WithCancel(ctx)
	defer cancel()
	stopping := reactor.Draining(ctx)
	go func() {
		select {
		case <-stopping:
			cancel()
		case <-running.Done():
		}
	}()
	var failed []error
	unavailable := false
	clearing := func(itemType string) func(context.Context, string) error {
		return func(ctx context.Context, id string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			_, err := r.clearer.Clear(ctx, access.Resource{Type: itemType, ID: id})
			if err != nil && !errors.Is(err, context.Canceled) {
				failed = append(failed, err)
			}
			if errors.Is(err, access.ErrUnavailable) {
				unavailable = true
				cancel()
			}
			return err
		}
	}
	more, err := r.sweep(running, budget, clearing)
	if unavailable {
		return false, fmt.Errorf("sweeper: the pass ended early: %w", errors.Join(failed...))
	}
	if ctx.Err() == nil && running.Err() != nil {
		return false, errors.Join(failed...)
	}
	return more, err
}
