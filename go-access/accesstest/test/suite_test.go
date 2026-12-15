package accesstest_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/accesstest"
)

type constant struct {
	decision bool
	err      error
}

func (c constant) Evaluate(context.Context, access.Freshness, access.Evaluation) (bool, error) {
	return c.decision, c.err
}

func (c constant) Evaluations(_ context.Context, _ access.Freshness, evaluations []access.Evaluation) ([]bool, error) {
	decisions := make([]bool, len(evaluations))
	for i := range decisions {
		decisions[i] = c.decision
	}
	return decisions, c.err
}

func (c constant) Search(context.Context, access.Freshness, access.Search) (access.Page, error) {
	return access.Page{}, c.err
}

func (c constant) Write(context.Context, access.Write) (string, error) {
	return "token", c.err
}

func (constant) Limits() access.Limits {
	return access.Limits{MaxSearch: 10, MaxUpdates: 10, MaxPreconditions: 10}
}

const childEnv = "ACCESSTEST_BROKEN_PROVIDER"

var cases = []string{
	"writes_use_TOUCH,_and_a_precondition_decides_a_write",
	"every_write_returns_a_token,_and_a_read_at_that_token_reflects_it",
	"a_bulk_check_answers_in_order,_split_past_the_provider's_cap",
	"a_lookup_keeps_one_limit_along_its_cursor",
	"an_unknown_permission_is_an_error",
	"a_mistyped_id_is_refused,_not_an_error",
	"a_wrong_key_is_an_error,_not_a_refusal",
}

func TestRun_FailsEveryCaseOfABrokenProvider(t *testing.T) {
	providers := map[string]constant{
		"allows everything":  {decision: true},
		"refuses everything": {},
		"fails everything":   {err: errors.New("down")},
	}
	if name, ok := os.LookupEnv(childEnv); ok {
		provider := func(*testing.T) accesstest.Provider { return providers[name] }
		accesstest.Suite{New: provider, NewWrongKey: provider, Bulk: 100}.Run(t)
		return
	}
	for name := range providers {
		t.Run(name, func(t *testing.T) {
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRun_FailsEveryCaseOfABrokenProvider$", "-test.v")
			child.Env = append(os.Environ(), childEnv+"="+name)
			out, err := child.CombinedOutput()
			if _, ok := errors.AsType[*exec.ExitError](err); !ok {
				t.Fatalf("the suite's run: got %v, want a failure", err)
			}
			for _, c := range cases {
				if !strings.Contains(string(out), "--- FAIL: TestRun_FailsEveryCaseOfABrokenProvider/"+c+" ") {
					t.Errorf("case %s did not fail:\n%s", c, out)
				}
			}
		})
	}
}

func TestRun_PanicsOnAMissingField(t *testing.T) {
	provider := func(*testing.T) accesstest.Provider { return constant{} }
	for field, suite := range map[string]accesstest.Suite{
		"New":         {NewWrongKey: provider, Bulk: 1},
		"NewWrongKey": {New: provider, Bulk: 1},
		"Bulk":        {New: provider, NewWrongKey: provider},
	} {
		t.Run(field, func(t *testing.T) {
			defer func() {
				message, _ := recover().(string)
				if !strings.HasPrefix(message, "accesstest: ") || !strings.Contains(message, "requires "+field) {
					t.Errorf("got panic %q, want one naming %s", message, field)
				}
			}()
			suite.Run(t)
		})
	}
}
