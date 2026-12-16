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
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	name           = "tree"
	minConnections = 3
)

// Tree is the record of the tree in PostgreSQL, as package tree's Service
// keeps it.
type Tree interface {
	// Sweep runs one pass that finishes deletes as opts says, and reports
	// whether another can do more.
	Sweep(ctx context.Context, opts tree.SweepOptions) (more bool, err error)
}

// Clearer removes every relationship that names an item, as go-access/postgres's
// Applier does. An error that matches access.ErrUnavailable means that no other
// item could be cleared now either.
type Clearer interface {
	Clear(ctx context.Context, item access.Resource) (string, error)
}

// Dependencies is what a [Sweeper] is built from. Every field is required.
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

// Policy is how a [Sweeper] runs. Every field is required.
type Policy struct {
	// Interval is how long after a pass the next one starts.
	Interval time.Duration

	// Batch is the most rows one pass removes. A pass that leaves more is
	// followed by another at once.
	Batch int

	// Age is tree.SweepOptions.Age: how old a file outside a directory being
	// deleted must be.
	Age time.Duration

	// Shutdown is the time Shutdown has. A pass that a shutdown didn't stop by
	// half of it is cancelled.
	Shutdown time.Duration
}

// Sweeper runs the passes. One that fails to clear an item leaves it for a
// later pass and goes on, but one the access engine doesn't answer ends there.
// A shutdown ends a pass once the clearing in hand returns. Whatever a pass
// leaves, the next one finds.
type Sweeper struct {
	*sweep.Sweeper
}

// New returns the Sweeper over d that runs as p says. It performs no I/O.
//
// New returns [ErrPool] when d.Pool allows fewer than three open
// connections. Three are the minimum for one sweeper alone, and a relay over
// the same pool needs one more. It returns an error for an Interval, a Batch, or
// a Shutdown that isn't positive. New panics when a field of d is nil, or p.Age
// isn't positive.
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
	if most := d.Pool.Stats().MaxOpenConnections; most > 0 && most < minConnections {
		return nil, fmt.Errorf("%w, and it allows %d", ErrPool, most)
	}
	s, err := sweep.New(sqlate.Wrap(d.Pool, sqlatepg.Dialect{}), []sweep.Registration{{
		Name:      name,
		Reclaimer: &reclaimer{tree: d.Tree, clearer: d.Clearer, age: p.Age},
		Policy:    sweep.Policy{Interval: p.Interval, Budget: p.Batch},
	}}, p.Shutdown, d.Logger, sweep.Options{})
	if err != nil {
		return nil, fmt.Errorf("sweeper: %w", err)
	}
	return &Sweeper{Sweeper: s}, nil
}

// Nudge wakes the Sweeper for a pass as soon as it is free. It never blocks,
// and nudges that arrive before that pass starts share it.
func (s *Sweeper) Nudge() { s.Sweeper.Nudge(name) }

type reclaimer struct {
	tree    Tree
	clearer Clearer
	age     time.Duration
}

func (r *reclaimer) Pass(ctx context.Context, budget int) (bool, error) {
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
	more, err := r.tree.Sweep(running, tree.SweepOptions{
		Batch:          budget,
		Age:            r.age,
		ClearFile:      clearing("file"),
		ClearDirectory: clearing("directory"),
	})
	if unavailable {
		return false, fmt.Errorf("sweeper: the pass ended early: %w", errors.Join(failed...))
	}
	if ctx.Err() == nil && running.Err() != nil {
		return false, errors.Join(failed...)
	}
	return more, err
}
