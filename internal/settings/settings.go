package settings

import (
	"errors"
	"fmt"
	"os"

	"github.com/standards-lab/go-database"
)

// Settings is how to reach both stores. Database is finalized.
type Settings struct {
	Database        database.Config
	SpiceDBEndpoint string
	SpiceDBKey      string
}

// Load reads PostgreSQL's SPIKE_DATABASE_HOST, _PORT, _NAME, _USER, and
// _PASSWORD, and SpiceDB's SPICEDB_ENDPOINT and SPICEDB_KEY. All are
// required: the error names every one that is unset or empty, and task, the
// mise task that sets them. The zero pool takes go-database's defaults, and
// go-database's other SPIKE_DATABASE variables override it. Connections to
// PostgreSQL don't use TLS.
func Load(task string, pool database.Config) (Settings, error) {
	const endpoint, key = "SPICEDB_ENDPOINT", "SPICEDB_KEY"
	const prefix = "SPIKE"
	names := database.NewEnv(prefix)
	var missing []error
	for _, name := range []string{names.Host, names.Port, names.Name, names.User, names.Password, endpoint, key} {
		if os.Getenv(name) == "" {
			missing = append(missing, fmt.Errorf("%s is not set; run through `mise run %s`", name, task))
		}
	}
	if len(missing) > 0 {
		return Settings{}, errors.Join(missing...)
	}
	pool.Options = map[string]string{"sslmode": "disable"}
	if err := pool.Finalize(prefix); err != nil {
		return Settings{}, fmt.Errorf("read the database settings: %w", err)
	}
	return Settings{Database: pool, SpiceDBEndpoint: os.Getenv(endpoint), SpiceDBKey: os.Getenv(key)}, nil
}
