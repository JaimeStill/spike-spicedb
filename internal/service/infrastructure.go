package service

import (
	"context"
	"log/slog"

	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/lifecycle"
	"github.com/standards-lab/go-core/logging"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-database/postgres"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/schema"
)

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
	n.Relationships = g.Define("relationships", n.newRelationships)
}

func (n *Nodes) newLifecycleConfig(s *graph.Scope) (lifecycle.Config, error) {
	return s.Use(n.Config).Lifecycle, nil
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

func (n *Nodes) newRelationships(s *graph.Scope) (*access.Relationships, error) {
	return access.NewRelationships(s.Use(n.AccessProvider)), nil
}
