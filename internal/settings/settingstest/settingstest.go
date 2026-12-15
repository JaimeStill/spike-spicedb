package settingstest

import (
	"context"
	"io"
	"strings"
	"testing"
)

// Required returns the name of every variable settings.Load requires.
func Required() []string {
	return []string{
		"SPIKE_DATABASE_HOST", "SPIKE_DATABASE_PORT", "SPIKE_DATABASE_NAME", "SPIKE_DATABASE_USER", "SPIKE_DATABASE_PASSWORD",
		"SPICEDB_ENDPOINT", "SPICEDB_KEY",
	}
}

// Refusal calls run, a composition root's Run, and returns what it wrote to
// stderr. It fails the test when run doesn't return 1 or writes to stdout.
func Refusal(t *testing.T, run func(ctx context.Context, stdout, stderr io.Writer) int) string {
	t.Helper()
	var stdout, stderr strings.Builder
	if code := run(t.Context(), &stdout, &stderr); code != 1 {
		t.Errorf("Run returned %d, want 1", code)
	}
	if stdout.Len() > 0 {
		t.Errorf("Run wrote to stdout:\n%s", stdout.String())
	}
	return stderr.String()
}
