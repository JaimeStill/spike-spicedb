package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const (
	defaultTimeout = 2 * time.Second
	defaultMargin  = 3 * time.Second
)

// Options are an [Applier]'s optional settings.
type Options struct {
	// Timeout bounds an item's state read and relationship write together, or
	// its clearing, from the moment the item's lock is held. Zero is 2 seconds.
	Timeout time.Duration

	// Delay is how old an event must be before [Applier.Handle] applies it. A
	// write that timed out can still reach the engine, and Handle corrects one
	// that lands before it runs, so Delay must be longer than Timeout. The
	// difference is the margin such a write has to land in. Zero is Timeout
	// and 3 seconds, which is 5 seconds under the default Timeout.
	Delay time.Duration
}

// Applier brings one item's relationships to what its record requires, and
// clears those of an item whose record is gone. An Applier is safe for
// concurrent use when its State is, and Appliers over one database exclude
// each other, in one process or several.
type Applier struct {
	db            *sqlate.DB
	relationships *access.Relationships
	state         State
	timeout       time.Duration
	delay         time.Duration
	store         *store
}

// New returns the Applier that locks items and reads their state through db,
// a PostgreSQL session, and writes through relationships. It performs no I/O,
// and panics when db, relationships, or state is nil, the timeout is negative,
// or a delay that is set is not longer than the timeout.
func New(db *sqlate.DB, relationships *access.Relationships, state State, opts Options) *Applier {
	if db == nil {
		panic("postgres: New requires a DB")
	}
	if relationships == nil {
		panic("postgres: New requires a Relationships")
	}
	if state == nil {
		panic("postgres: New requires a State")
	}
	if opts.Timeout < 0 {
		panic("postgres: New requires an Options.Timeout of zero or more")
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.Delay == 0 {
		opts.Delay = opts.Timeout + defaultMargin
	}
	if opts.Delay <= opts.Timeout {
		panic("postgres: New requires an Options.Delay longer than the timeout")
	}
	return &Applier{
		db:            db,
		relationships: relationships,
		state:         state,
		timeout:       opts.Timeout,
		delay:         opts.Delay,
		store:         newStore(db.Dialect()),
	}
}

// Verify prepares the statement that locks an item against the database, so
// one PostgreSQL can't run fails at startup and not at the first change. It
// runs nothing. A program calls it before it serves.
func (a *Applier) Verify(ctx context.Context) error {
	if err := a.store.verify(ctx, a.db); err != nil {
		return fmt.Errorf("postgres: verify: %w", err)
	}
	return nil
}

// Apply locks the change's item, reads its state, narrowed to change.Subject
// when there is one, makes at most one relationship write, and releases the
// lock. The write holds the state's updates and a Delete for each relationship
// in change.Left that they don't name. With nothing to write, as for an item that no longer exists and left
// nothing, Apply succeeds with no write and an empty token; otherwise it
// returns the write's token, which access.AtLeast takes.
//
// Two applies of one item never overlap, and the state is read after the lock
// is held, so a change applied again after a later one writes the later
// state. Applies of different items don't wait on each other.
//
// A relationship of another item is refused with [ErrOtherItem]. ctx bounds
// the waits for a free connection and for the lock: ending it during either
// returns an error matching ctx.Err, with no state read and nothing written.
// Once the lock is held, ending it stops neither the state read nor the
// write, which [Options.Timeout] bounds. After any other error the write may
// have been made, and one the timeout ended may still reach the engine after
// a later one, so the caller applies the change again until it succeeds.
// Applying a change again is always safe.
func (a *Applier) Apply(ctx context.Context, change Change) (string, error) {
	if err := ownLeft(change); err != nil {
		return "", err
	}
	token, err := a.locked(ctx, change.Item, func(ctx context.Context, tx *sqlate.Tx) (string, error) {
		return a.converge(ctx, tx, change)
	})
	if err != nil {
		return "", fmt.Errorf("postgres: apply %+v: %w", change.Item, err)
	}
	return token, nil
}

// Clear locks item as [Applier.Apply] does, removes every relationship that
// names it with access.Relationships.Clear, releases the lock, and returns the
// clearing's token. It reads no state. So it waits for an apply of the item
// that holds the lock, and removes what that apply wrote, and an apply that
// waits for it reads the state after it.
//
// The caller first commits the record that the item is gone, so that a [State]
// read from then on requires nothing of it. Until then, a later apply writes
// the item's relationships again. The lock covers the item alone, so an apply
// of another item whose record still names this one as a subject can also
// write one during the clearing or after it.
//
// ctx bounds the waits for a free connection and for the lock, and ending it
// during either leaves everything in place. Once the lock is held,
// [Options.Timeout] alone bounds the clearing, as for Apply. An item with no
// type or no id is refused with access.ErrIncompleteObject. After any other
// error the clearing may be partly done, so the caller repeats it until it
// succeeds, which is always safe. A write an earlier apply's timeout ended can
// still reach the engine after the clearing, and only another clearing removes
// it.
func (a *Applier) Clear(ctx context.Context, item access.Resource) (string, error) {
	token, err := a.locked(ctx, item, func(ctx context.Context, _ *sqlate.Tx) (string, error) {
		return a.relationships.Clear(ctx, item)
	})
	if err != nil {
		return "", fmt.Errorf("postgres: clear %+v: %w", item, err)
	}
	return token, nil
}

func (a *Applier) locked(ctx context.Context, item access.Resource, run func(context.Context, *sqlate.Tx) (string, error)) (string, error) {
	beginning, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	begun := false
	token, err := a.db.Transact(beginning, func(tx *sqlate.Tx) (string, error) {
		if begun = stop(); !begun {
			return "", ctx.Err()
		}
		if err := a.store.lockItem(ctx, tx, item); err != nil {
			return "", fmt.Errorf("lock: %w", err)
		}
		running, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.timeout)
		defer cancel()
		return run(running, tx)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if !begun && ctx.Err() != nil {
		err = fmt.Errorf("begin: %w", ctx.Err())
	}
	return token, err
}

func (a *Applier) converge(ctx context.Context, tx *sqlate.Tx, change Change) (string, error) {
	required, err := a.state(ctx, tx, change.Item, change.Subject)
	if err != nil {
		return "", fmt.Errorf("read the state: %w", err)
	}
	updates, err := merge(change, required)
	if err != nil {
		return "", err
	}
	if len(updates) == 0 {
		return "", nil
	}
	return a.relationships.Write(ctx, access.Write{Updates: updates})
}

func ownLeft(change Change) error {
	for _, r := range change.Left {
		if r.Resource != change.Item {
			return fmt.Errorf("%w: %+v left by %+v", ErrOtherItem, r, change.Item)
		}
	}
	return nil
}

func merge(change Change, required []access.Update) ([]access.Update, error) {
	named := make(map[access.Relationship]struct{}, len(required)+len(change.Left))
	for _, u := range required {
		if u.Relationship.Resource != change.Item {
			return nil, fmt.Errorf("%w: %+v in the state", ErrOtherItem, u.Relationship)
		}
		named[u.Relationship] = struct{}{}
	}
	updates := slices.Clone(required)
	for _, r := range change.Left {
		if _, ok := named[r]; ok {
			continue
		}
		named[r] = struct{}{}
		updates = append(updates, access.Update{Operation: access.Delete, Relationship: r})
	}
	return updates, nil
}
