package relay

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/reactor"
	"github.com/standards-lab/go-messaging/outbox"
	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
)

const defaultTimeout = 10 * time.Second

// Applier applies the change an event holds, as go-access/postgres's does.
type Applier interface {
	// Handle applies e's change once e is old enough.
	Handle(ctx context.Context, e event.Event) error

	// HandleBound is the longest Handle takes apart from its waits for a free
	// connection and the item's lock.
	HandleBound() time.Duration
}

// Relay gives each committed event to its Applier, in the order the events
// were inserted among those committed. An event whose apply fails stays in
// the outbox, holds back those behind it, and is retried at the next pass; only
// one the Applier marks permanent is quarantined. The relay holds an event's
// row and a connection while the Applier waits for the event to be old enough,
// and a stop waits for the event in hand.
type Relay struct {
	source *outbox.Relay
	handle reactor.Func[event.Event]
}

// New returns the relay over the outbox box in the database pool reaches. It
// waits poll between passes, and opts configures it as go-messaging's
// [outbox.RelayOptions] says, with a zero Timeout meaning 10 seconds. Without
// a Report, no one hears of a failed or quarantined event. It performs no I/O.
//
// New returns [ErrPool] when pool allows one open connection, and
// [ErrTimeout] when opts.Timeout is not longer than applier's HandleBound. Two
// connections are the minimum for one relay over pool; others over the same
// pool each need one more. New panics when pool, box, or applier is nil, or on
// a poll or an option that [outbox.Outbox.Relay] refuses.
func New(pool *sql.DB, box *outbox.Outbox, applier Applier, poll time.Duration, opts outbox.RelayOptions) (*Relay, error) {
	if pool == nil {
		panic("relay: New requires a pool")
	}
	if box == nil {
		panic("relay: New requires an Outbox")
	}
	if applier == nil {
		panic("relay: New requires an Applier")
	}
	if pool.Stats().MaxOpenConnections == 1 {
		return nil, fmt.Errorf("%w, and it allows one", ErrPool)
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	source := box.Relay(sqlate.Wrap(pool, sqlatepg.Dialect{}), poll, opts)
	if bound := applier.HandleBound(); opts.Timeout <= bound {
		return nil, fmt.Errorf("%w: %v is not longer than %v", ErrTimeout, opts.Timeout, bound)
	}
	return &Relay{source: source, handle: applier.Handle}, nil
}

// Receive runs the relay's passes until ctx ends, then settles the event in
// hand and returns nil. With a positive Drain it then makes one last pass, so
// on a context already ended it makes that pass alone.
func (r *Relay) Receive(ctx context.Context) error {
	return r.source.Receive(ctx, r.handle)
}

// Reactor returns the relay as a component that starts, reports its
// readiness, and drains. Each call returns a new one.
func (r *Relay) Reactor(opts reactor.Options) *reactor.Reactor[event.Event] {
	return reactor.New(r.source, r.handle, opts)
}
