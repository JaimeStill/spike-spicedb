package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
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
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, err := tree.New(ctx, cfg.databaseDSN)
	if err != nil {
		return fmt.Errorf("open the tree: %w", err)
	}
	defer func() { err = errors.Join(err, t.Close()) }()
	provider, err := spicedb.New(cfg.spicedbEndpoint, cfg.spicedbKey)
	if err != nil {
		return fmt.Errorf("open the access authority: %w", err)
	}
	defer func() { err = errors.Join(err, provider.Close()) }()
	if err := provider.WriteSchema(ctx, schema.Text); err != nil {
		return err
	}

	s := scenario{
		tree:          t,
		authority:     access.New(provider),
		relationships: access.NewRelationships(provider),
		out:           stdout,
	}
	return s.run(ctx)
}

type config struct {
	databaseDSN     string
	spicedbEndpoint string
	spicedbKey      string
}

func loadConfig() (config, error) {
	var cfg config
	var errs []error
	for _, v := range []struct {
		name  string
		value *string
	}{
		{"DATABASE_DSN", &cfg.databaseDSN},
		{"SPICEDB_ENDPOINT", &cfg.spicedbEndpoint},
		{"SPICEDB_KEY", &cfg.spicedbKey},
	} {
		*v.value = os.Getenv(v.name)
		if *v.value == "" {
			errs = append(errs, fmt.Errorf("%s is not set; run through `mise run scenario`", v.name))
		}
	}
	return cfg, errors.Join(errs...)
}
