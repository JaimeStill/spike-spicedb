package relay

import "errors"

var (
	// ErrPool refuses a pool limited to one open connection. The relay holds
	// one for the event's row while the Applier takes a second, so with one
	// the Applier would wait for the relay that is waiting for it.
	ErrPool = errors.New("relay: the pool must allow at least two open connections")

	// ErrTimeout refuses a deadline for each event that isn't longer than the
	// Applier's HandleBound: an event that had to wait the whole delay could
	// then never be applied, and would hold back every event behind it.
	ErrTimeout = errors.New("relay: each event's timeout must be longer than the applier's bound")
)
