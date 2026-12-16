//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/JaimeStill/spike-spicedb/go-access/postgres"
)

func TestClear_WaitsForAnApplyAlreadyWritingAndRemovesWhatItWrote(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine()
	held := hold(t, e)
	apply := start(t.Context(), r.applier(e), postgres.Change{Item: item})
	receive(t, "write", held.arrived)

	r.remove(t, item)
	clear := startClear(t.Context(), r.applier(e), item)
	r.awaitWaiters(t, 1)

	held.release()
	expectApplied(t, "apply", apply, token(1))
	expectApplied(t, "clearing", clear, clearing(1))
	if !e.holds() {
		t.Errorf("the engine holds %v, want nothing", e.links)
	}
}

func TestClear_HoldsBackAnApplyThatThenReadsTheStateAfterIt(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine(in(item, "a"))
	held := hold(t, e)
	clear := startClear(t.Context(), r.applier(e), item)
	receive(t, "clearing", held.arrived)

	apply := start(t.Context(), r.applier(e), postgres.Change{Item: item})
	r.awaitWaiters(t, 1)
	if reads := r.reads.Load(); reads != 0 {
		t.Errorf("%d state reads while the clearing holds the item, want 0", reads)
	}
	r.remove(t, item)

	held.release()
	expectApplied(t, "clearing", clear, clearing(1))
	expectApplied(t, "apply", apply, "")
	if !e.holds() {
		t.Errorf("the engine holds %v, want nothing", e.links)
	}
}

func TestClear_DoesNotHoldBackAnotherItem(t *testing.T) {
	r := newRecords(t)
	item, other := document("plan"), document("budget")
	r.place(t, other, "a")
	stuck, free := newEngine(), newEngine()
	held := hold(t, stuck)
	clear := startClear(t.Context(), r.applier(stuck), item)
	receive(t, "held clearing", held.arrived)

	expectApplied(t, "other item's apply", start(t.Context(), r.applier(free), postgres.Change{Item: other}), token(1))
	expectApplied(t, "other item's clearing", startClear(t.Context(), r.applier(free), other), clearing(1))
	expectClearings(t, stuck)

	held.release()
	expectApplied(t, "held clearing", clear, clearing(1))
}

func TestClear_StopsWaitingForTheItemWhenItsCallerGivesUp(t *testing.T) {
	r := newRecords(t)
	item := document("plan")
	r.place(t, item, "a")
	e := newEngine()
	held := hold(t, e)
	apply := start(t.Context(), r.applier(e), postgres.Change{Item: item})
	receive(t, "write", held.arrived)

	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	clear := startClear(ctx, r.applier(e), item)
	r.awaitWaiters(t, 1)
	giveUp()
	if got := receive(t, "abandoned clearing", clear); !errors.Is(got.err, context.Canceled) || got.token != "" {
		t.Errorf("abandoned clearing: %q, %v, want no token and context.Canceled", got.token, got.err)
	}
	r.awaitWaiters(t, 0)

	held.release()
	expectApplied(t, "apply", apply, token(1))
	expectClearings(t, e)
}

func TestClear_ReleasesTheItemAfterAFailure(t *testing.T) {
	failure := errors.New("engine down")
	r := newRecords(t)
	item := document("plan")
	e := newEngine(in(item, "a"))
	e.before = func(context.Context) error { return failure }
	if got, err := r.applier(e).Clear(t.Context(), item); !errors.Is(err, failure) || got != "" {
		t.Errorf("Clear: %q, %v, want no token and an error that wraps %v", got, err, failure)
	}

	e.before = nil
	expectApplied(t, "repeated clearing", startClear(t.Context(), r.applier(e), item), clearing(1))
	if !e.holds() {
		t.Errorf("the engine holds %v, want nothing", e.links)
	}
}
