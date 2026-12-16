package service

import (
	"context"
	"errors"
	"time"

	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-web-sdk"

	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const applyTimeout = 2 * time.Second

// Statements verifies, at startup, the statements of every package that
// reads the migrated tree or locks an item in it.
type Statements struct {
	verifiers []verifier
}

type verifier interface {
	Verify(ctx context.Context) error
}

// Start prepares each package's statements against the database and joins
// their failures, each of which names its statement.
func (s *Statements) Start(ctx context.Context) error {
	var errs []error
	for _, v := range s.verifiers {
		errs = append(errs, v.Verify(ctx))
	}
	return errors.Join(errs...)
}

func defineDomain(g *graph.Graph, n *Nodes) {
	n.Tree = g.Define("tree", n.newTree)
	n.Applier = g.Define("applier", n.newApplier)
	n.Changes = g.Define("changes", n.newChanges)
	n.Lists = g.Define("lists", n.newLists)
	n.Groups = g.Define("groups", n.newGroups)
	n.Sharing = g.Define("sharing", n.newSharing)
	n.Items = g.Define("items", n.newItems)
	n.Statements = g.Define("statements", n.newStatements)
}

func (n *Nodes) newTree(s *graph.Scope) (*tree.Service, error) {
	return tree.New(s.Use(n.Database).Conn())
}

func (n *Nodes) newApplier(s *graph.Scope) (*accesspg.Applier, error) {
	records := s.Use(n.Tree)
	state := changes.State(records, s.Use(n.Groups), s.Use(n.Sharing))
	return accesspg.New(records.DB(), s.Use(n.Relationships), state, accesspg.Options{Timeout: applyTimeout}), nil
}

func (n *Nodes) newChanges(s *graph.Scope) (*changes.Service, error) {
	records := s.Use(n.Tree)
	return changes.New(changes.Dependencies{
		DB:       records.DB(),
		Tree:     records,
		Groups:   s.Use(n.Groups),
		Grants:   s.Use(n.Sharing),
		Recorder: s.Use(n.Recorder),
		Applier:  s.Use(n.Applier),
	}, changes.Options{LevelLimit: s.Use(n.Config).LevelLimit}), nil
}

func (n *Nodes) newLists(s *graph.Scope) (*lists.Service, error) {
	return lists.New(s.Use(n.Tree).DB(), s.Use(n.Authority))
}

func (n *Nodes) newGroups(s *graph.Scope) (*groups.Service, error) {
	return groups.New(s.Use(n.Tree).DB())
}

func (n *Nodes) newSharing(s *graph.Scope) (*sharing.Service, error) {
	return sharing.New(s.Use(n.Tree).DB(), s.Use(n.Inspector))
}

func (n *Nodes) newItems(s *graph.Scope) (*items.Service, error) {
	return items.New(items.Dependencies{
		DB:        s.Use(n.Tree).DB(),
		Authority: s.Use(n.Authority),
		Lists:     s.Use(n.Lists),
		Changes:   s.Use(n.Changes),
		Groups:    s.Use(n.Groups),
		Sharing:   s.Use(n.Sharing),
	})
}

func (n *Nodes) newStatements(s *graph.Scope) (*Statements, error) {
	return &Statements{verifiers: []verifier{
		s.Use(n.Applier), s.Use(n.Lists), s.Use(n.Groups), s.Use(n.Sharing), s.Use(n.Items),
	}}, nil
}

func mountAPI(s *graph.Scope, n *Nodes) *web.Group {
	api := web.NewGroup("/api")
	api.Use(s.Use(n.DevelopmentCallers).Middleware)
	sweepers := items.Sweepers{Items: s.Use(n.Sweeper), Groups: s.Use(n.GroupSweeper)}
	for _, g := range items.Routes(s.Use(n.Items), sweepers, s.Use(n.Logger)) {
		api.Mount(g)
	}
	return api
}
