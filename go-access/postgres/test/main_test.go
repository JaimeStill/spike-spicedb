//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/standards-lab/go-database"
	databasepg "github.com/standards-lab/go-database/postgres"
	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/postgres/pgtest"
)

const (
	prefix   = "SPIKE"
	adminDSN = "SPIKE_DATABASE_ADMIN_DSN"
	failsafe = 30 * time.Second
)

func TestMain(m *testing.M) {
	cfg, err := settings()
	if err == nil {
		err = os.Setenv(adminDSN, dsn(cfg))
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "integration:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func settings() (database.Config, error) {
	names := database.NewEnv(prefix)
	var missing []error
	for _, name := range []string{names.Host, names.Port, names.Name, names.User, names.Password} {
		if os.Getenv(name) == "" {
			missing = append(missing, fmt.Errorf("%s is not set; run through `mise run test:integration`", name))
		}
	}
	if len(missing) > 0 {
		return database.Config{}, errors.Join(missing...)
	}
	cfg := database.Config{Options: map[string]string{"sslmode": "disable"}}
	if err := cfg.Finalize(prefix); err != nil {
		return database.Config{}, fmt.Errorf("read the database settings: %w", err)
	}
	return cfg, nil
}

func dsn(cfg database.Config) string {
	query := url.Values{}
	for name, value := range cfg.Options {
		query.Set(name, value)
	}
	return (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(cfg.User, cfg.Password),
		Host:     net.JoinHostPort(cfg.Host, strconv.Itoa(*cfg.Port)),
		Path:     "/" + cfg.Name,
		RawQuery: query.Encode(),
	}).String()
}

func open(t *testing.T) *sqlate.DB {
	t.Helper()
	cfg, err := settings()
	if err != nil {
		t.Fatal(err)
	}
	created := pgtest.Create(t, adminDSN, "access")
	if err := created.Pool.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&cfg.Name); err != nil {
		t.Fatalf("read the database's name: %v", err)
	}
	pool, err := databasepg.New(cfg)
	if err != nil {
		t.Fatalf("open PostgreSQL: %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Shutdown(context.Background()); err != nil {
			t.Errorf("close PostgreSQL: %v", err)
		}
	})
	if err := pool.Start(t.Context()); err != nil {
		t.Fatalf("start PostgreSQL: %v", err)
	}
	return sqlate.Wrap(pool.Conn(), sqlatepg.Dialect{})
}
