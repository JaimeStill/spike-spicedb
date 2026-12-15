package measure_test

import (
	"strings"
	"testing"

	"github.com/JaimeStill/spike-spicedb/internal/measure"
	"github.com/JaimeStill/spike-spicedb/internal/settings/settingstest"
)

func TestRunNamesEveryMissingSetting(t *testing.T) {
	for _, name := range settingstest.Required() {
		t.Setenv(name, "")
	}
	got := settingstest.Refusal(t, measure.Run)
	for _, name := range settingstest.Required() {
		if want := name + " is not set; run through `mise run measure`"; !strings.Contains(got, want) {
			t.Errorf("stderr lacks %q:\n%s", want, got)
		}
	}
}

func TestRunLimitsItsConnections(t *testing.T) {
	for _, name := range settingstest.Required() {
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
			if got := settingstest.Refusal(t, measure.Run); !strings.Contains(got, c.want) {
				t.Errorf("stderr lacks %q:\n%s", c.want, got)
			}
		})
	}
}
