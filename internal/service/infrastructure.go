package service

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/lifecycle"
	"github.com/standards-lab/go-core/logging"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-database/postgres"
	"github.com/standards-lab/go-messaging/outbox"
	messagingpg "github.com/standards-lab/go-messaging/postgres"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/schema"
)

const eventSource = "spike-spicedb"

// AccessProvider is the SpiceDB provider as a part of the service's
// lifecycle.
type AccessProvider struct {
	*spicedb.Client
}

// Start writes the access model's schema to SpiceDB.
func (p *AccessProvider) Start(ctx context.Context) error {
	return p.WriteSchema(ctx, schema.Text)
}

// Shutdown closes the connection to SpiceDB.
func (p *AccessProvider) Shutdown(context.Context) error {
	return p.Close()
}

func defineInfrastructure(g *graph.Graph, n *Nodes) {
	n.LifecycleConfig = g.Define("lifecycle config", n.newLifecycleConfig)
	n.Logger = g.Define("logger", n.newLogger)
	n.Database = g.Define("database", n.newDatabase)
	n.AccessProvider = g.Define("access provider", n.newAccessProvider)
	n.Authority = g.Define("authority", n.newAuthority)
	n.Inspector = g.Define("inspector", n.newInspector)
	n.Relationships = g.Define("relationships", n.newRelationships)
	n.Outbox = g.Define("outbox", n.newOutbox)
	n.Recorder = g.Define("recorder", n.newRecorder)
}

func (n *Nodes) newLifecycleConfig(s *graph.Scope) (lifecycle.Config, error) {
	cfg := s.Use(n.Config).Lifecycle
	request, handling := requestTimeout+applyTimeout, s.Use(n.Applier).HandleBound()
	if budget := cfg.ShutdownTimeout.Duration(); budget < request+handling {
		return lifecycle.Config{}, fmt.Errorf(
			"%s is %v, but must be at least %v: %v for the last request, then %v for the relay's event in hand",
			cfg.Env.ShutdownTimeout, budget, request+handling, request, handling)
	}
	return cfg, nil
}

func (n *Nodes) newLogger(s *graph.Scope) (*slog.Logger, error) {
	return logging.New(s.Use(n.Writer), s.Use(n.Config).Log), nil
}

func (n *Nodes) newDatabase(s *graph.Scope) (*database.DB, error) {
	return postgres.New(s.Use(n.Config).Database)
}

func (n *Nodes) newAccessProvider(s *graph.Scope) (*AccessProvider, error) {
	cfg := s.Use(n.Config)
	client, err := spicedb.New(cfg.SpiceDBEndpoint, cfg.SpiceDBKey)
	if err != nil {
		return nil, err
	}
	return &AccessProvider{Client: client}, nil
}

func (n *Nodes) newAuthority(s *graph.Scope) (*access.Authority, error) {
	return access.New(s.Use(n.AccessProvider)), nil
}

func (n *Nodes) newInspector(s *graph.Scope) (*access.Inspector, error) {
	return access.NewInspector(s.Use(n.AccessProvider)), nil
}

func (n *Nodes) newRelationships(s *graph.Scope) (*access.Relationships, error) {
	return access.NewRelationships(s.Use(n.AccessProvider)), nil
}

func (n *Nodes) newOutbox(*graph.Scope) (*outbox.Outbox, error) {
	return outbox.New(messagingpg.Outbox())
}

func (n *Nodes) newRecorder(s *graph.Scope) (*changes.Recorder, error) {
	return event.NewRecorder(s.Use(n.Outbox).Sink(), eventSource, event.Options{}), nil
}
