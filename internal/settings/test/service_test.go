package settings_test

import (
	"strings"
	"testing"
	"time"

	"github.com/standards-lab/go-core/logging"

	"github.com/JaimeStill/spike-spicedb/internal/settings"
)

func setService(t *testing.T, variables map[string]string) {
	t.Helper()
	set(t, complete)
	for _, name := range []string{
		"SPIKE_SERVER_HOST", "SPIKE_SERVER_PORT", "SPIKE_LOG_LEVEL", "SPIKE_LOG_FORMAT", "SPIKE_SHUTDOWN_TIMEOUT",
	} {
		t.Setenv(name, variables[name])
	}
	allowed, ok := variables[settings.AllowDevelopmentCallers]
	if !ok {
		allowed = "true"
	}
	t.Setenv(settings.AllowDevelopmentCallers, allowed)
}

func TestLoadServiceReadsEverySetting(t *testing.T) {
	setService(t, map[string]string{
		"SPIKE_SERVER_HOST": "::1", "SPIKE_SERVER_PORT": "0", "SPIKE_LOG_LEVEL": "debug", "SPIKE_SHUTDOWN_TIMEOUT": "7s",
	})
	got, err := settings.LoadService("task")
	if err != nil {
		t.Fatal(err)
	}
	if got.Database.Name != "tree" || got.SpiceDBKey != "key" {
		t.Errorf("the stores are %q and %q, want tree and key", got.Database.Name, got.SpiceDBKey)
	}
	if addr := got.Server.Addr(); addr != "[::1]:0" {
		t.Errorf("the address is %s, want [::1]:0", addr)
	}
	if got.Log.Level != logging.LevelDebug || got.Lifecycle.ShutdownTimeout.Duration() != 7*time.Second {
		t.Errorf("level %s and shutdown %s, want debug and 7s", got.Log.Level, got.Lifecycle.ShutdownTimeout.Duration())
	}
}

func TestLoadServiceDefaults(t *testing.T) {
	setService(t, nil)
	got, err := settings.LoadService("task")
	if err != nil {
		t.Fatal(err)
	}
	if got.Server.Host != "127.0.0.1" {
		t.Errorf("the host is %q, want 127.0.0.1", got.Server.Host)
	}
	if got.Lifecycle.ShutdownTimeout.Duration() != 20*time.Second {
		t.Errorf("the shutdown has %v, want 20s", got.Lifecycle.ShutdownTimeout)
	}
}

func TestLoadServiceRequiresLoopback(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "::", "192.0.2.1", "localhost", "example.com"} {
		t.Run(host, func(t *testing.T) {
			setService(t, map[string]string{"SPIKE_SERVER_HOST": host})
			if _, err := settings.LoadService("task"); err == nil || !strings.Contains(err.Error(), `SPIKE_SERVER_HOST is "`+host+`", not a loopback IP address`) {
				t.Errorf("LoadService: %v, want a refusal of the host", err)
			}
		})
	}
}

func TestLoadServiceRequiresThatDevelopmentCallersAreAllowed(t *testing.T) {
	for _, value := range []string{"", "false", "yes"} {
		t.Run(value, func(t *testing.T) {
			setService(t, map[string]string{settings.AllowDevelopmentCallers: value})
			if _, err := settings.LoadService("task"); err == nil || !strings.Contains(err.Error(), settings.AllowDevelopmentCallers+" is not true") {
				t.Errorf("LoadService: %v, want a refusal that names the variable", err)
			}
		})
	}
}

func TestLoadServiceJoinsEveryRefusal(t *testing.T) {
	setService(t, map[string]string{
		settings.AllowDevelopmentCallers: "", "SPIKE_SERVER_HOST": "0.0.0.0", "SPIKE_LOG_LEVEL": "loud", "SPIKE_SHUTDOWN_TIMEOUT": "-1s",
	})
	t.Setenv("SPICEDB_KEY", "")
	_, err := settings.LoadService("task")
	if err == nil {
		t.Fatal("LoadService accepted five bad settings")
	}
	for _, want := range []string{
		"SPICEDB_KEY is not set; run through `mise run task`", settings.AllowDevelopmentCallers, "SPIKE_SERVER_HOST", "log settings", "lifecycle settings",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
}
