package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-database/postgres"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
	"github.com/JaimeStill/spike-spicedb/schema"
)

// Run runs the scenario, writing each check's answers to stdout and an error
// to stderr. It returns 0 when every answer is the expected one, and 1
// otherwise.
func Run(ctx context.Context, stdout, stderr io.Writer) int {
	if err := run(ctx, stdout); err != nil {
		_, _ = fmt.Fprintln(stderr, "scenario:", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, stdout io.Writer) (err error) {
	cfg, err := settings.Load("scenario", database.Config{})
	if err != nil {
		return err
	}
	db, err := postgres.New(cfg.Database)
	if err != nil {
		return fmt.Errorf("open PostgreSQL: %w", err)
	}
	defer func() { err = errors.Join(err, db.Shutdown(context.WithoutCancel(ctx))) }()
	if err := db.Start(ctx); err != nil {
		return fmt.Errorf("open PostgreSQL: %w", err)
	}
	t, err := tree.New(db.Conn())
	if err != nil {
		return fmt.Errorf("open the tree: %w", err)
	}
	if err := t.Start(ctx); err != nil {
		return fmt.Errorf("open the tree: %w", err)
	}
	known, err := groups.New(t.DB())
	if err != nil {
		return fmt.Errorf("open the groups: %w", err)
	}
	provider, err := spicedb.New(cfg.SpiceDBEndpoint, cfg.SpiceDBKey)
	if err != nil {
		return fmt.Errorf("open the access authority: %w", err)
	}
	defer func() { err = errors.Join(err, provider.Close()) }()
	if err := provider.WriteSchema(ctx, schema.Text); err != nil {
		return err
	}

	s := scenario{
		tree:          t,
		groups:        known,
		authority:     access.New(provider),
		relationships: access.NewRelationships(provider),
		out:           stdout,
	}
	return s.run(ctx)
}
