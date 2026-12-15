package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/reactor"
	"github.com/standards-lab/go-messaging/outbox"

	"github.com/JaimeStill/spike-spicedb/internal/relay"
)

const (
	relayPoll    = time.Second
	relayTimeout = 8 * time.Second
)

func defineReactors(g *graph.Graph, n *Nodes) {
	n.Reactors = g.Group("reactors")
	n.Relay = g.Define("relay", n.newRelay, graph.In(n.Reactors), graph.After(n.Statements))
}

func (n *Nodes) newRelay(s *graph.Scope) (*reactor.Reactor[event.Event], error) {
	r, err := relay.New(s.Use(n.Database).Conn(), s.Use(n.Outbox), s.Use(n.Applier), relayPoll, outbox.RelayOptions{
		Timeout: relayTimeout,
		Report:  report(s.Use(n.Logger)),
	})
	if err != nil {
		return nil, err
	}
	return r.Reactor(reactor.Options{}), nil
}

func report(logger *slog.Logger) func(ctx context.Context, err error) {
	return func(ctx context.Context, err error) {
		if _, ok := errors.AsType[*outbox.QuarantineError](err); ok {
			logger.ErrorContext(ctx, "a recorded change will never be applied", "error", err)
			return
		}
		logger.WarnContext(ctx, "the relay will try again", "error", err)
	}
}
