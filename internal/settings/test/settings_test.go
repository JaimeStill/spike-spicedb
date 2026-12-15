package settings_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/standards-lab/go-database"

	"github.com/JaimeStill/spike-spicedb/internal/settings"
)

var complete = map[string]string{
	"SPIKE_DATABASE_HOST":     "db.example",
	"SPIKE_DATABASE_PORT":     "6543",
	"SPIKE_DATABASE_NAME":     "tree",
	"SPIKE_DATABASE_USER":     "writer",
	"SPIKE_DATABASE_PASSWORD": "secret",
	"SPICEDB_ENDPOINT":        "spicedb.example:50051",
	"SPICEDB_KEY":             "key",
}

func set(t *testing.T, variables map[string]string) {
	t.Helper()
	for _, name := range []string{"SPIKE_DATABASE_MAX_OPEN_CONNS", "SPIKE_DATABASE_MAX_IDLE_CONNS"} {
		t.Setenv(name, "")
	}
	for name := range complete {
		t.Setenv(name, variables[name])
	}
}

func TestLoadReadsEverySetting(t *testing.T) {
	set(t, complete)
	got, err := settings.Load("task", database.Config{})
	if err != nil {
		t.Fatal(err)
	}
	db := got.Database
	if db.Host != "db.example" || *db.Port != 6543 || db.Name != "tree" || db.User != "writer" || db.Password != "secret" {
		t.Errorf("database: host %q, port %d, name %q, user %q, password %q", db.Host, *db.Port, db.Name, db.User, db.Password)
	}
	if want := map[string]string{"sslmode": "disable"}; !maps.Equal(db.Options, want) {
		t.Errorf("options: %v, want %v", db.Options, want)
	}
	if got.SpiceDBEndpoint != "spicedb.example:50051" || got.SpiceDBKey != "key" {
		t.Errorf("SpiceDB: endpoint %q, key %q", got.SpiceDBEndpoint, got.SpiceDBKey)
	}
}

func TestLoadSizesThePool(t *testing.T) {
	set(t, complete)
	for _, c := range []struct {
		name       string
		pool       database.Config
		open, idle int
	}{
		{"defaults", database.Config{}, 25, 5},
		{"the caller's", database.Config{MaxOpenConns: new(40), MaxIdleConns: new(30)}, 40, 30},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := settings.Load("task", c.pool)
			if err != nil {
				t.Fatal(err)
			}
			if open, idle := *got.Database.MaxOpenConns, *got.Database.MaxIdleConns; open != c.open || idle != c.idle {
				t.Errorf("%d open and %d idle, want %d and %d", open, idle, c.open, c.idle)
			}
		})
	}
}

func TestLoadNamesEachMissingSetting(t *testing.T) {
	for name := range complete {
		t.Run(name, func(t *testing.T) {
			variables := maps.Clone(complete)
			delete(variables, name)
			set(t, variables)
			_, err := settings.Load("task", database.Config{})
			if want := name + " is not set; run through `mise run task`"; err == nil || err.Error() != want {
				t.Errorf("Load: %v, want %s", err, want)
			}
		})
	}
}

func TestLoadNamesAllMissingSettingsAtOnce(t *testing.T) {
	set(t, nil)
	_, err := settings.Load("task", database.Config{})
	if err == nil {
		t.Fatal("Load succeeded with nothing set")
	}
	for name := range complete {
		if !strings.Contains(err.Error(), name+" is not set") {
			t.Errorf("the error doesn't name %s:\n%v", name, err)
		}
	}
}

func TestLoadRefusesAnInvalidPort(t *testing.T) {
	for _, port := range []string{"none", "70000"} {
		t.Run(port, func(t *testing.T) {
			variables := maps.Clone(complete)
			variables["SPIKE_DATABASE_PORT"] = port
			set(t, variables)
			if _, err := settings.Load("task", database.Config{}); err == nil {
				t.Errorf("Load accepted port %s", port)
			}
		})
	}
}
