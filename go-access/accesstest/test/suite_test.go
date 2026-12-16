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

func (c constant) ReadRelationships(context.Context, access.Freshness, access.Inspection) (access.RelationshipPage, error) {
	return access.RelationshipPage{}, c.err
}

func (c constant) Write(context.Context, access.Write) (string, error) {
	return "token", c.err
}

func (c constant) Clear(context.Context, access.Resource) (string, error) {
	return "token", c.err
}

func (constant) Limits() access.Limits {
	return access.Limits{MaxSearch: 10, MaxRelationships: 10, MaxUpdates: 10, MaxPreconditions: 10}
}

const childEnv = "ACCESSTEST_BROKEN_PROVIDER"

var cases = []string{
	"writes_use_TOUCH,_and_a_precondition_decides_a_write",
	"every_write_returns_a_token,_and_a_read_at_that_token_reflects_it",
	"a_bulk_check_answers_in_order,_split_past_the_provider's_cap",
	"a_lookup_keeps_one_limit_along_its_cursor",
	"a_read_of_relationships_pages_through_a_resource's_own,_each_once",
	"a_read_of_relationships_keeps_to_its_limit,_which_can_change_along_its_token",
	"a_read_of_relationships_reflects_the_last_write",
	"a_clearing_removes_every_relationship_that_names_an_object,_and_no_other",
	"an_unknown_permission_is_an_error",
	"a_mistyped_id_is_refused,_not_an_error",
	"a_wrong_key_is_an_error,_not_a_refusal",
	"a_write_the_engine_doesn't_answer_is_told_from_one_it_refuses",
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
	for want, suite := range map[string]accesstest.Suite{
		"accesstest: Suite.Run requires New":              {NewWrongKey: provider, Bulk: 1},
		"accesstest: Suite.Run requires NewWrongKey":      {New: provider, Bulk: 1},
		"accesstest: Suite.Run requires Bulk, at least 1": {New: provider, NewWrongKey: provider},
	} {
		t.Run(want, func(t *testing.T) {
			defer func() {
				if got := recover(); got != want {
					t.Errorf("panic %v, want %q", got, want)
				}
			}()
			suite.Run(t)
		})
	}
}
