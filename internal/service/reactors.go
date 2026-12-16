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

	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/relay"
	"github.com/JaimeStill/spike-spicedb/internal/sweeper"
)

const (
	relayPoll    = time.Second
	relayTimeout = 8 * time.Second

	sweepInterval = 30 * time.Second
	sweepBatch    = 100
	sweepAge      = time.Minute
	groupSweepAge = 5 * time.Second
)

func defineReactors(g *graph.Graph, n *Nodes) {
	n.Reactors = g.Group("reactors")
	n.Relay = g.Define("relay", n.newRelay, graph.In(n.Reactors), graph.After(n.Statements))
	n.Sweeper = g.Define("sweeper", n.newSweeper, graph.In(n.Reactors), graph.After(n.Statements))
	n.GroupSweeper = g.Define("group sweeper", n.newGroupSweeper, graph.In(n.Reactors), graph.After(n.Statements))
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

func (n *Nodes) newSweeper(s *graph.Scope) (*sweeper.Sweeper, error) {
	applier := s.Use(n.Applier)
	return sweeper.New(sweeper.Dependencies{
		Pool:    s.Use(n.Database).Conn(),
		Tree:    s.Use(n.Tree),
		Clearer: applier,
		Logger:  s.Use(n.Logger),
	}, sweepPolicy(applier, sweepAge))
}

func (n *Nodes) newGroupSweeper(s *graph.Scope) (*sweeper.Sweeper, error) {
	applier := s.Use(n.Applier)
	return sweeper.NewGroups(sweeper.GroupDependencies{
		Pool:    s.Use(n.Database).Conn(),
		Groups:  s.Use(n.Groups),
		Clearer: applier,
		Logger:  s.Use(n.Logger),
	}, sweepPolicy(applier, groupSweepAge))
}

func sweepPolicy(applier *accesspg.Applier, age time.Duration) sweeper.Policy {
	return sweeper.Policy{Interval: sweepInterval, Batch: sweepBatch, Age: age, Shutdown: applier.HandleBound()}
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
