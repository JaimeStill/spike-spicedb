package relay_test

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/reactor"
	"github.com/standards-lab/go-messaging/outbox"
	messagingpg "github.com/standards-lab/go-messaging/postgres"
	"github.com/standards-lab/sqlate/sqltest"

	"github.com/JaimeStill/spike-spicedb/internal/relay"
)

type applier struct {
	bound   time.Duration
	handled []string
}

func (a *applier) Handle(_ context.Context, e event.Event) error {
	a.handled = append(a.handled, e.ID)
	return nil
}

func (a *applier) HandleBound() time.Duration { return a.bound }

func newOutbox(t *testing.T) *outbox.Outbox {
	t.Helper()
	box, err := outbox.New(messagingpg.Outbox())
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestNew_RefusesAPoolOfOneConnection(t *testing.T) {
	for _, test := range []struct {
		open int
		want error
	}{
		{open: 0},
		{open: 1, want: relay.ErrPool},
		{open: 2},
	} {
		pool, _ := sqltest.Open(t)
		pool.SetMaxOpenConns(test.open)
		r, err := relay.New(pool, newOutbox(t), &applier{}, time.Second, outbox.RelayOptions{})
		if !errors.Is(err, test.want) || (r == nil) != (test.want != nil) {
			t.Errorf("over a pool of %d: %v, %v, want %v", test.open, r, err, test.want)
		}
		if test.want != nil && !strings.Contains(err.Error(), "at least two") {
			t.Errorf("over a pool of %d: %v, want it to name the minimum, two", test.open, err)
		}
	}
}

func TestNew_RefusesATimeoutTheApplierCanOutlast(t *testing.T) {
	for _, test := range []struct {
		name    string
		timeout time.Duration
		bound   time.Duration
		want    error
	}{
		{"the default past the bound", 0, 10*time.Second - 1, nil},
		{"the default at the bound", 0, 10 * time.Second, relay.ErrTimeout},
		{"the caller's past the bound", time.Minute, 10 * time.Second, nil},
		{"the caller's at the bound", time.Second, time.Second, relay.ErrTimeout},
	} {
		t.Run(test.name, func(t *testing.T) {
			pool, _ := sqltest.Open(t)
			_, err := relay.New(pool, newOutbox(t), &applier{bound: test.bound}, time.Second, outbox.RelayOptions{Timeout: test.timeout})
			if !errors.Is(err, test.want) {
				t.Errorf("error %v, want %v", err, test.want)
			}
		})
	}
}

func TestNew_PanicsOnAWiringMistake(t *testing.T) {
	pool, _ := sqltest.Open(t)
	box := newOutbox(t)
	for want, build := range map[string]func() (*relay.Relay, error){
		"relay: New requires a pool": func() (*relay.Relay, error) {
			return relay.New(nil, box, &applier{}, time.Second, outbox.RelayOptions{})
		},
		"relay: New requires an Outbox": func() (*relay.Relay, error) {
			return relay.New(pool, nil, &applier{}, time.Second, outbox.RelayOptions{})
		},
		"relay: New requires an Applier": func() (*relay.Relay, error) {
			return relay.New(pool, box, nil, time.Second, outbox.RelayOptions{})
		},
	} {
		t.Run(want, func(t *testing.T) {
			defer func() {
				if got := recover(); got != want {
					t.Errorf("recovered %v, want %q", got, want)
				}
			}()
			_, _ = build()
		})
	}
}

func claimed(t *testing.T, id string) sqltest.Response {
	t.Helper()
	h, data, err := event.Encode(event.Event{ID: id, Source: "test", Type: "test.changed", Data: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return sqltest.Response{Columns: []string{"seq", "header", "data"}, Rows: [][]driver.Value{{int64(1), header, data}}}
}

func TestReactor_GivesEachEventToTheApplier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		published, none := sqltest.Response{Affected: 1}, sqltest.Response{Columns: []string{"seq", "header", "data"}}
		pool, recorder := sqltest.Open(t, claimed(t, "a"), published, claimed(t, "b"), published, none)
		a := &applier{}
		r, err := relay.New(pool, newOutbox(t), a, time.Hour, outbox.RelayOptions{
			Report: func(_ context.Context, err error) { t.Errorf("reported %v", err) },
		})
		if err != nil {
			t.Fatal(err)
		}
		running := r.Reactor(reactor.Options{})
		if err := running.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !running.Ready() || recorder.Pending() != 0 {
			t.Errorf("ready %v with %d responses left, want ready with none", running.Ready(), recorder.Pending())
		}
		if err := running.Shutdown(t.Context()); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
		if want := []string{"a", "b"}; !slices.Equal(a.handled, want) {
			t.Errorf("handled %q, want %q", a.handled, want)
		}
	})
}
