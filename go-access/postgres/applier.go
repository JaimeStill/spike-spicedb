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
	// Timeout bounds an item's state read and relationship write together,
	// from the moment the item's lock is held. Zero is 2 seconds.
	Timeout time.Duration

	// Delay is how old an event must be before [Applier.Handle] applies it. A
	// write that timed out can still reach the engine, and Handle corrects one
	// that lands before it runs, so Delay must be longer than Timeout. The
	// difference is the margin such a write has to land in. Zero is Timeout
	// and 3 seconds, which is 5 seconds under the default Timeout.
	Delay time.Duration
}

// Applier brings one item's relationships to what its record requires. An
// Applier is safe for concurrent use when its State is, and Appliers over one
// database exclude each other, in one process or several.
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
	beginning, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	begun := false
	token, err := a.db.Transact(beginning, func(tx *sqlate.Tx) (string, error) {
		if begun = stop(); !begun {
			return "", ctx.Err()
		}
		if err := a.store.lockItem(ctx, tx, change.Item); err != nil {
			return "", fmt.Errorf("lock: %w", err)
		}
		return a.converge(context.WithoutCancel(ctx), tx, change)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if !begun && ctx.Err() != nil {
		err = fmt.Errorf("begin: %w", ctx.Err())
	}
	if err != nil {
		return "", fmt.Errorf("postgres: apply %+v: %w", change.Item, err)
	}
	return token, nil
}

func (a *Applier) converge(ctx context.Context, tx *sqlate.Tx, change Change) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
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
