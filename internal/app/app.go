package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
	files, err := openTree(ctx, cfg.databaseDSN)
	if err != nil {
		return fmt.Errorf("open the tree: %w", err)
	}
	defer func() { err = errors.Join(err, files.close()) }()
	authority, err := openAccess(ctx, cfg.spicedbEndpoint, cfg.spicedbKey)
	if err != nil {
		return fmt.Errorf("open the access authority: %w", err)
	}
	defer func() { err = errors.Join(err, authority.close()) }()

	s := scenario{tree: files, access: authority, out: stdout}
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
	for name, value := range map[string]*string{
		"DATABASE_DSN":     &cfg.databaseDSN,
		"SPICEDB_ENDPOINT": &cfg.spicedbEndpoint,
		"SPICEDB_KEY":      &cfg.spicedbKey,
	} {
		*value = os.Getenv(name)
		if *value == "" {
			errs = append(errs, fmt.Errorf("%s is not set; run through `mise run scenario`", name))
		}
	}
	return cfg, errors.Join(errs...)
}
