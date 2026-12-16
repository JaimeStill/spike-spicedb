package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/standards-lab/go-core/event"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Handle applies the [Change] in e's data as [Applier.Apply] does, once e is
// older than [Options.Delay]. It is the handler of a relay over the service's
// committed events, and reads neither e's type nor its subject, so the caller
// gives it only events that hold a Change.
//
// The delay counts from e's time, when the event was recorded, not from its
// commit, so a transaction that stays open after it records the event
// shortens the margin. An event with no time, or with one in the future,
// waits the whole delay from now. ctx ends the wait, with an error matching
// ctx.Err.
//
// Data that doesn't decode to a whole Change is refused at once, with an
// error marked [event.Permanent]: malformed JSON, no item, a subject or a
// relationship in Left with a part missing, or, matching [ErrOtherItem], a
// relationship of another item.
// Handle marks no other failure, whether PostgreSQL's, the access engine's, or
// the [State]'s, because the change still has to be applied: a relay retries
// the event until it succeeds.
func (a *Applier) Handle(ctx context.Context, e event.Event) error {
	change, err := decode(e.Data)
	if err != nil {
		return event.Permanent(fmt.Errorf("postgres: decode the change of event %s: %w", e.ID, err))
	}
	if err := a.awaitDelay(ctx, e.Time); err != nil {
		return fmt.Errorf("postgres: wait to apply event %s: %w", e.ID, err)
	}
	_, err = a.Apply(ctx, change)
	return err
}

// HandleBound returns the longest [Applier.Handle] takes apart from its waits
// for a free connection and the item's lock: the delay and the timeout
// together. A relay must allow each event longer than that.
func (a *Applier) HandleBound() time.Duration {
	return a.delay + a.timeout
}

func (a *Applier) awaitDelay(ctx context.Context, recorded time.Time) error {
	wait := time.Until(recorded.Add(a.delay))
	if recorded.IsZero() || wait > a.delay {
		wait = a.delay
	}
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func decode(data []byte) (Change, error) {
	var change Change
	if err := json.Unmarshal(data, &change); err != nil {
		return Change{}, err
	}
	if change.Item.Type == "" || change.Item.ID == "" {
		return Change{}, errors.New("no item")
	}
	if err := ownLeft(change); err != nil {
		return Change{}, err
	}
	if s := change.Subject; s != (access.Subject{}) && (s.Type == "" || s.ID == "") {
		return Change{}, fmt.Errorf("a subject with a part missing: %+v", s)
	}
	for _, r := range change.Left {
		if !whole(r) {
			return Change{}, fmt.Errorf("a relationship with a part missing: %+v", r)
		}
	}
	return change, nil
}

func whole(r access.Relationship) bool {
	return r.Relation != "" && r.Subject.Type != "" && r.Subject.ID != ""
}
