//go:build integration

package spicedb_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/accesstest"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
)

const model = `
definition user {}

definition group {
	relation member: user
}

definition document {
	relation viewer: user | group#member
	relation author: user
	permission view = viewer
}
`

func environment(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s is unset; run the suite with `mise run test:integration`", name)
	}
	return value
}

func engine(t *testing.T) *spicedb.Client {
	t.Helper()
	client := connect(t, environment(t, "SPICEDB_ENDPOINT"), environment(t, "SPICEDB_KEY"))
	if err := client.WriteSchema(t.Context(), model); err != nil {
		t.Fatalf("WriteSchema: %v", err)
	}
	return client
}

func conformance(broken func(*spicedb.Client) accesstest.Provider) accesstest.Suite {
	return accesstest.Suite{
		New: func(t *testing.T) accesstest.Provider { return broken(engine(t)) },
		NewWrongKey: func(t *testing.T) accesstest.Provider {
			return broken(connect(t, environment(t, "SPICEDB_ENDPOINT"), environment(t, "SPICEDB_KEY")+"-wrong"))
		},
		Bulk: spicedb.EvaluationBatch + 1,
	}
}

func TestConformance(t *testing.T) {
	conformance(func(c *spicedb.Client) accesstest.Provider { return c }).Run(t)
}

type ignoresPreconditions struct{ *spicedb.Client }

func (p ignoresPreconditions) Write(ctx context.Context, write access.Write) (string, error) {
	write.Preconditions = nil
	return p.Client.Write(ctx, write)
}

type appliesARefusedWrite struct{ *spicedb.Client }

func (p appliesARefusedWrite) Write(ctx context.Context, write access.Write) (string, error) {
	token, err := p.Client.Write(ctx, write)
	if errors.Is(err, access.ErrPreconditionFailed) {
		_, applied := p.Client.Write(ctx, access.Write{Updates: write.Updates})
		return "", errors.Join(err, applied)
	}
	return token, err
}

type misnamesFailures struct{ *spicedb.Client }

func (p misnamesFailures) Write(ctx context.Context, write access.Write) (string, error) {
	token, err := p.Client.Write(ctx, write)
	if err != nil {
		err = errors.Join(access.ErrPreconditionFailed, err)
	}
	return token, err
}

type createsForTouch struct{ *spicedb.Client }

func (p createsForTouch) Write(ctx context.Context, write access.Write) (string, error) {
	for _, u := range write.Updates {
		if u.Operation == access.Touch {
			write.Preconditions = append(write.Preconditions, access.Precondition{Requirement: access.MustNotExist, Relationship: u.Relationship})
		}
	}
	return p.Client.Write(ctx, write)
}

type losesTheToken struct{ *spicedb.Client }

func (p losesTheToken) Write(ctx context.Context, write access.Write) (string, error) {
	_, err := p.Client.Write(ctx, write)
	return "", err
}

type ignoresFreshness struct{ *spicedb.Client }

func (p ignoresFreshness) Evaluate(ctx context.Context, _ access.Freshness, evaluation access.Evaluation) (bool, error) {
	return p.Client.Evaluate(ctx, access.Freshness{}, evaluation)
}

type answersOutOfOrder struct{ *spicedb.Client }

func (p answersOutOfOrder) Evaluations(ctx context.Context, freshness access.Freshness, evaluations []access.Evaluation) ([]bool, error) {
	decisions, err := p.Client.Evaluations(ctx, freshness, evaluations)
	slices.Reverse(decisions)
	return decisions, err
}

type refusesPastTheCap struct{ *spicedb.Client }

func (p refusesPastTheCap) Evaluations(ctx context.Context, freshness access.Freshness, evaluations []access.Evaluation) ([]bool, error) {
	decisions, err := p.Client.Evaluations(ctx, freshness, evaluations[:min(len(evaluations), spicedb.EvaluationBatch)])
	return append(decisions, make([]bool, len(evaluations)-len(decisions))...), err
}

type stopsAtOnePage struct{ *spicedb.Client }

func (p stopsAtOnePage) Search(ctx context.Context, freshness access.Freshness, search access.Search) (access.Page, error) {
	page, err := p.Client.Search(ctx, freshness, search)
	page.Token = ""
	return page, err
}

type repeatsItsFirstPage struct{ *spicedb.Client }

func (p repeatsItsFirstPage) Search(ctx context.Context, freshness access.Freshness, search access.Search) (access.Page, error) {
	search.Token = ""
	return p.Client.Search(ctx, freshness, search)
}

type refusesOnFailure struct{ *spicedb.Client }

func (p refusesOnFailure) Evaluate(ctx context.Context, freshness access.Freshness, evaluation access.Evaluation) (bool, error) {
	decision, _ := p.Client.Evaluate(ctx, freshness, evaluation)
	return decision, nil
}

type failsOnRefusal struct{ *spicedb.Client }

func (p failsOnRefusal) Evaluate(ctx context.Context, freshness access.Freshness, evaluation access.Evaluation) (bool, error) {
	decision, err := p.Client.Evaluate(ctx, freshness, evaluation)
	if err == nil && !decision {
		err = errors.New("no such relationship")
	}
	return decision, err
}

type readsOnePage struct{ *spicedb.Client }

func (p readsOnePage) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	page, err := p.Client.ReadRelationships(ctx, freshness, inspection)
	page.Token = ""
	return page, err
}

type repeatsAPage struct{ *spicedb.Client }

func (p repeatsAPage) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	first := inspection.Token == ""
	if inspection.Token == "again" {
		inspection.Token = ""
	}
	page, err := p.Client.ReadRelationships(ctx, freshness, inspection)
	if first && page.Token != "" {
		page.Token = "again"
	}
	return page, err
}

type readsEveryRelation struct{ *spicedb.Client }

func (p readsEveryRelation) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	inspection.Relation = ""
	return p.Client.ReadRelationships(ctx, freshness, inspection)
}

type ignoresTheReadsLimit struct{ *spicedb.Client }

func (p ignoresTheReadsLimit) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	inspection.Limit = p.Limits().MaxRelationships
	return p.Client.ReadRelationships(ctx, freshness, inspection)
}

type bindsTheReadsLimit struct{ *spicedb.Client }

func (p bindsTheReadsLimit) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	limit, token, _ := strings.Cut(inspection.Token, "|")
	if limit != "" && limit != strconv.Itoa(inspection.Limit) {
		return access.RelationshipPage{}, access.ErrInvalidToken
	}
	inspection.Token = token
	page, err := p.Client.ReadRelationships(ctx, freshness, inspection)
	if page.Token != "" {
		page.Token = strconv.Itoa(inspection.Limit) + "|" + page.Token
	}
	return page, err
}

type readsRelationshipsAtAnyFreshness struct{ *spicedb.Client }

func (p readsRelationshipsAtAnyFreshness) ReadRelationships(ctx context.Context, _ access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	return p.Client.ReadRelationships(ctx, access.Freshness{}, inspection)
}

type readsNothingOnFailure struct{ *spicedb.Client }

func (p readsNothingOnFailure) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	page, _ := p.Client.ReadRelationships(ctx, freshness, inspection)
	return page, nil
}

type clearsBy struct {
	*spicedb.Client
	api     *authzed.Client
	deletes func(access.Resource) []*v1.DeleteRelationshipsRequest
}

func (p clearsBy) Clear(ctx context.Context, object access.Resource) (token string, err error) {
	for _, request := range p.deletes(object) {
		response, err := p.api.DeleteRelationships(ctx, request)
		if err != nil {
			return "", err
		}
		token = response.DeletedAt.Token
	}
	return token, nil
}

func byResource(object access.Resource) *v1.DeleteRelationshipsRequest {
	return &v1.DeleteRelationshipsRequest{RelationshipFilter: &v1.RelationshipFilter{ResourceType: object.Type, OptionalResourceId: object.ID}}
}

func bySubject(object access.Resource) *v1.DeleteRelationshipsRequest {
	return &v1.DeleteRelationshipsRequest{RelationshipFilter: &v1.RelationshipFilter{
		OptionalSubjectFilter: &v1.SubjectFilter{SubjectType: object.Type, OptionalSubjectId: object.ID},
	}}
}

func clearsAfter(change func(resource, subject *v1.DeleteRelationshipsRequest)) func(access.Resource) []*v1.DeleteRelationshipsRequest {
	return func(object access.Resource) []*v1.DeleteRelationshipsRequest {
		resource, subject := byResource(object), bySubject(object)
		change(resource, subject)
		return []*v1.DeleteRelationshipsRequest{resource, subject}
	}
}

type losesTheClearingsToken struct{ *spicedb.Client }

func (p losesTheClearingsToken) Clear(ctx context.Context, object access.Resource) (string, error) {
	_, err := p.Client.Clear(ctx, object)
	return "", err
}

type returnsATokenFromBeforeTheClearing struct{ *spicedb.Client }

func (p returnsATokenFromBeforeTheClearing) Clear(ctx context.Context, object access.Resource) (string, error) {
	before, err := p.Client.Clear(ctx, access.Resource{Type: object.Type, ID: "unnamed"})
	if err != nil {
		return "", err
	}
	_, err = p.Client.Clear(ctx, object)
	return before, err
}

type failsWithNothingToClear struct {
	*spicedb.Client
	api *authzed.Client
}

func (p failsWithNothingToClear) Clear(ctx context.Context, object access.Resource) (string, error) {
	var deleted uint64
	var token string
	for _, request := range []*v1.DeleteRelationshipsRequest{byResource(object), bySubject(object)} {
		response, err := p.api.DeleteRelationships(ctx, request)
		if err != nil {
			return "", err
		}
		deleted += response.RelationshipsDeletedCount
		token = response.DeletedAt.Token
	}
	if deleted == 0 {
		return "", errors.New("no such object")
	}
	return token, nil
}

type hidesAnOutage struct{ *spicedb.Client }

func (p hidesAnOutage) Clear(ctx context.Context, object access.Resource) (string, error) {
	token, err := p.Client.Clear(ctx, object)
	if err != nil {
		err = errors.New(err.Error())
	}
	return token, err
}

type callsARefusalAnOutage struct{ *spicedb.Client }

func (p callsARefusalAnOutage) Clear(ctx context.Context, object access.Resource) (string, error) {
	token, err := p.Client.Clear(ctx, object)
	if err != nil {
		err = errors.Join(access.ErrUnavailable, err)
	}
	return token, err
}

const defectEnv = "CONFORMANCE_DEFECT"

func TestConformance_FailsADefect(t *testing.T) {
	const (
		preconditions = "writes_use_TOUCH,_and_a_precondition_decides_a_write"
		tokens        = "every_write_returns_a_token,_and_a_read_at_that_token_reflects_it"
		bulk          = "a_bulk_check_answers_in_order,_split_past_the_provider's_cap"
		lookups       = "a_lookup_keeps_one_limit_along_its_cursor"
		pages         = "a_read_of_relationships_pages_through_a_resource's_own,_each_once"
		limits        = "a_read_of_relationships_keeps_to_its_limit,_which_can_change_along_its_token"
		reflects      = "a_read_of_relationships_reflects_the_last_write"
		clears        = "a_clearing_removes_every_relationship_that_names_an_object,_and_no_other"
		unknown       = "an_unknown_permission_is_an_error"
		mistyped      = "a_mistyped_id_is_refused,_not_an_error"
		wrongKey      = "a_wrong_key_is_an_error,_not_a_refusal"
		outages       = "a_write_the_engine_doesn't_answer_is_told_from_one_it_refuses"
	)
	api := direct(t)
	clearing := func(deletes func(access.Resource) []*v1.DeleteRelationshipsRequest) func(*spicedb.Client) accesstest.Provider {
		return func(c *spicedb.Client) accesstest.Provider { return clearsBy{c, api, deletes} }
	}
	defects := map[string]struct {
		provider func(*spicedb.Client) accesstest.Provider
		failed   string
	}{
		"ignores preconditions":    {func(c *spicedb.Client) accesstest.Provider { return ignoresPreconditions{c} }, preconditions},
		"applies a refused write":  {func(c *spicedb.Client) accesstest.Provider { return appliesARefusedWrite{c} }, preconditions},
		"misnames failures":        {func(c *spicedb.Client) accesstest.Provider { return misnamesFailures{c} }, preconditions},
		"creates for TOUCH":        {func(c *spicedb.Client) accesstest.Provider { return createsForTouch{c} }, preconditions},
		"loses the token":          {func(c *spicedb.Client) accesstest.Provider { return losesTheToken{c} }, tokens},
		"ignores freshness":        {func(c *spicedb.Client) accesstest.Provider { return ignoresFreshness{c} }, tokens},
		"answers out of order":     {func(c *spicedb.Client) accesstest.Provider { return answersOutOfOrder{c} }, bulk},
		"refuses past the cap":     {func(c *spicedb.Client) accesstest.Provider { return refusesPastTheCap{c} }, bulk},
		"stops at one page":        {func(c *spicedb.Client) accesstest.Provider { return stopsAtOnePage{c} }, lookups},
		"repeats its first page":   {func(c *spicedb.Client) accesstest.Provider { return repeatsItsFirstPage{c} }, lookups},
		"reads one page":           {func(c *spicedb.Client) accesstest.Provider { return readsOnePage{c} }, pages},
		"repeats a relationship":   {func(c *spicedb.Client) accesstest.Provider { return repeatsAPage{c} }, pages},
		"reads every relation":     {func(c *spicedb.Client) accesstest.Provider { return readsEveryRelation{c} }, pages},
		"ignores a read's limit":   {func(c *spicedb.Client) accesstest.Provider { return ignoresTheReadsLimit{c} }, limits},
		"binds a read's limit":     {func(c *spicedb.Client) accesstest.Provider { return bindsTheReadsLimit{c} }, limits},
		"reads at any freshness":   {func(c *spicedb.Client) accesstest.Provider { return readsRelationshipsAtAnyFreshness{c} }, reflects},
		"reads nothing, wrong key": {func(c *spicedb.Client) accesstest.Provider { return readsNothingOnFailure{c} }, wrongKey},
		"clears as resource alone": {clearing(func(object access.Resource) []*v1.DeleteRelationshipsRequest {
			return []*v1.DeleteRelationshipsRequest{byResource(object)}
		}), clears},
		"clears as subject alone": {clearing(func(object access.Resource) []*v1.DeleteRelationshipsRequest {
			return []*v1.DeleteRelationshipsRequest{bySubject(object)}
		}), clears},
		"clears no subject through a relation": {clearing(clearsAfter(func(_, subject *v1.DeleteRelationshipsRequest) {
			subject.RelationshipFilter.OptionalSubjectFilter.OptionalRelation = &v1.SubjectFilter_RelationFilter{}
		})), clears},
		"clears from one resource type": {clearing(clearsAfter(func(_, subject *v1.DeleteRelationshipsRequest) {
			subject.RelationshipFilter.ResourceType = "document"
		})), clears},
		"clears through one relation": {clearing(clearsAfter(func(_, subject *v1.DeleteRelationshipsRequest) {
			subject.RelationshipFilter.OptionalRelation = "viewer"
		})), clears},
		"clears every id it is a prefix of": {clearing(clearsAfter(func(resource, _ *v1.DeleteRelationshipsRequest) {
			filter := resource.RelationshipFilter
			filter.OptionalResourceIdPrefix, filter.OptionalResourceId = filter.OptionalResourceId, ""
		})), clears},
		"clears every type's equal id": {clearing(clearsAfter(func(resource, _ *v1.DeleteRelationshipsRequest) {
			resource.RelationshipFilter.ResourceType = ""
		})), clears},
		"clears one batch as resource": {clearing(clearsAfter(func(resource, _ *v1.DeleteRelationshipsRequest) {
			resource.OptionalLimit, resource.OptionalAllowPartialDeletions = 1_000, true
		})), clears},
		"clears one batch as subject": {clearing(clearsAfter(func(_, subject *v1.DeleteRelationshipsRequest) {
			subject.OptionalLimit, subject.OptionalAllowPartialDeletions = 1_000, true
		})), clears},
		"loses the clearing's token":  {func(c *spicedb.Client) accesstest.Provider { return losesTheClearingsToken{c} }, clears},
		"returns an earlier token":    {func(c *spicedb.Client) accesstest.Provider { return returnsATokenFromBeforeTheClearing{c} }, clears},
		"fails with nothing to clear": {func(c *spicedb.Client) accesstest.Provider { return failsWithNothingToClear{c, api} }, clears},
		"refuses an unknown":          {func(c *spicedb.Client) accesstest.Provider { return refusesOnFailure{c} }, unknown},
		"fails on a mistyped id":      {func(c *spicedb.Client) accesstest.Provider { return failsOnRefusal{c} }, mistyped},
		"refuses a wrong key":         {func(c *spicedb.Client) accesstest.Provider { return refusesOnFailure{c} }, wrongKey},
		"hides an outage":             {func(c *spicedb.Client) accesstest.Provider { return hidesAnOutage{c} }, outages},
		"calls a refusal an outage":   {func(c *spicedb.Client) accesstest.Provider { return callsARefusalAnOutage{c} }, outages},
	}
	if name, ok := os.LookupEnv(defectEnv); ok {
		conformance(defects[name].provider).Run(t)
		return
	}
	for name, defect := range defects {
		t.Run(name, func(t *testing.T) {
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.v", "-test.run=^TestConformance_FailsADefect$/^"+defect.failed+"$")
			child.Env = append(os.Environ(), defectEnv+"="+name)
			out, err := child.CombinedOutput()
			if _, ok := errors.AsType[*exec.ExitError](err); !ok {
				t.Fatalf("the suite's run: got %v, want a failure:\n%s", err, out)
			}
			if !strings.Contains(string(out), "--- FAIL: TestConformance_FailsADefect/"+defect.failed+" ") {
				t.Errorf("case %s did not fail:\n%s", defect.failed, out)
			}
		})
	}
}
