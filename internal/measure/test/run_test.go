package measure_test

import (
	"strings"
	"testing"

	"github.com/JaimeStill/spike-spicedb/internal/measure"
)

var required = []string{
	"SPIKE_DATABASE_HOST", "SPIKE_DATABASE_PORT", "SPIKE_DATABASE_NAME", "SPIKE_DATABASE_USER", "SPIKE_DATABASE_PASSWORD",
	"SPICEDB_ENDPOINT", "SPICEDB_KEY",
}

func refusal(t *testing.T) string {
	t.Helper()
	var stdout, stderr strings.Builder
	if code := measure.Run(t.Context(), &stdout, &stderr); code != 1 {
		t.Errorf("Run returned %d, want 1", code)
	}
	if stdout.Len() > 0 {
		t.Errorf("Run wrote to stdout:\n%s", stdout.String())
	}
	return stderr.String()
}

func TestRunNamesEveryMissingSetting(t *testing.T) {
	for _, name := range required {
		t.Setenv(name, "")
	}
	got := refusal(t)
	for _, name := range required {
		if want := name + " is not set; run through `mise run measure`"; !strings.Contains(got, want) {
			t.Errorf("stderr lacks %q:\n%s", want, got)
		}
	}
}

func TestRunLimitsItsConnections(t *testing.T) {
	for _, name := range required {
		t.Setenv(name, "1")
	}
	for _, c := range []struct {
		name, open, idle, want string
	}{
		{"open", "", "100", "max_idle_conns (100) must not exceed max_open_conns (32)"},
		{"idle", "1", "", "max_idle_conns (32) must not exceed max_open_conns (1)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("SPIKE_DATABASE_MAX_OPEN_CONNS", c.open)
			t.Setenv("SPIKE_DATABASE_MAX_IDLE_CONNS", c.idle)
			if got := refusal(t); !strings.Contains(got, c.want) {
				t.Errorf("stderr lacks %q:\n%s", c.want, got)
			}
		})
	}
}
