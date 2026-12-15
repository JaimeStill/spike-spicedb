package identity_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/standards-lab/go-web-sdk"

	"github.com/JaimeStill/spike-spicedb/internal/identity"
)

func ask(t *testing.T, values ...string) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	var named []string
	development := identity.NewDevelopment(slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler := development.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		named = append(named, identity.Caller(r.Context()))
	}))
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	for _, v := range values {
		r.Header.Add(identity.Header, v)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w, named
}

func TestMiddlewareNamesTheCaller(t *testing.T) {
	for _, value := range []string{"a", "olivia", "01a275db-9cde-7661-b15d-b6ccfb021ce9", "Nora_2", strings.Repeat("x", 128)} {
		w, named := ask(t, value)
		if w.Code != http.StatusOK || len(named) != 1 || named[0] != value {
			t.Errorf("%q: status %d, named %q, want 200 and the value", value, w.Code, named)
		}
	}
}

func TestMiddlewareRefusesAnythingElse(t *testing.T) {
	for name, values := range map[string][]string{
		"no header":           nil,
		"an empty value":      {""},
		"two values":          {"olivia", "vera"},
		"one value twice":     {"olivia", "olivia"},
		"a list":              {"olivia,vera"},
		"129 characters":      {strings.Repeat("x", 129)},
		"a space":             {"olivia vera"},
		"a trailing newline":  {"olivia\n"},
		"a wildcard":          {"*"},
		"a subject set":       {"staff#member"},
		"a letter past ASCII": {"zoë"},
	} {
		t.Run(name, func(t *testing.T) {
			w, named := ask(t, values...)
			if w.Code != http.StatusUnauthorized || len(named) != 0 {
				t.Errorf("status %d, named %q, want 401 and the next handler never reached", w.Code, named)
			}
			if got := w.Header().Get("Content-Type"); got != web.ProblemMediaType {
				t.Errorf("Content-Type %q, want %q", got, web.ProblemMediaType)
			}
			if w.Header().Get("WWW-Authenticate") == "" {
				t.Error("a 401 without a WWW-Authenticate header")
			}
		})
	}
}

func TestStartWarnsThatCallersAreNotAuthenticated(t *testing.T) {
	var log bytes.Buffer
	if err := identity.NewDevelopment(slog.New(slog.NewTextHandler(&log, nil))).Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := log.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "callers are not authenticated") {
		t.Errorf("the log is %q, want a warning that callers are not authenticated", got)
	}
}

func TestCallerPanicsOutsideTheMiddleware(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Caller returned without a middleware")
		}
	}()
	identity.Caller(t.Context())
}
