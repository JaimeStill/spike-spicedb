package spicedb_test

import (
	"fmt"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	rpcstatus "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
)

func search(limit int) access.Search {
	return access.Search{
		Subject:      access.Subject{Type: "group", ID: "eng", Relation: "member"},
		Action:       access.Action{Name: "view"},
		ResourceType: "document",
		Limit:        limit,
	}
}

func found(id string) *v1.LookupResourcesResponse {
	return &v1.LookupResourcesResponse{
		ResourceObjectId:  id,
		Permissionship:    v1.LookupPermissionship_LOOKUP_PERMISSIONSHIP_HAS_PERMISSION,
		AfterResultCursor: &v1.Cursor{Token: "after-" + id},
	}
}

func TestReads_SendEachFreshness(t *testing.T) {
	cases := map[string]struct {
		freshness access.Freshness
		want      *v1.Consistency
	}{
		"fastest":           {access.Freshness{}, minimizeLatency},
		"at least as fresh": {access.AtLeast("written"), atLeastAsFresh("written")},
		"fully consistent":  {access.Consistent(), fullyConsistent},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := &standIn{}
			a := access.New(serve(t, s))
			if _, err := a.Evaluate(t.Context(), c.freshness, evaluation("allowed")); err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if _, err := a.Evaluations(t.Context(), c.freshness, []access.Evaluation{evaluation("allowed")}); err != nil {
				t.Fatalf("Evaluations: %v", err)
			}
			if _, err := a.Search(t.Context(), c.freshness, search(1)); err != nil {
				t.Fatalf("Search: %v", err)
			}
			for read, got := range map[string]*v1.Consistency{
				"Evaluate":    s.checks[0].Consistency,
				"Evaluations": s.bulks[0].Consistency,
				"Search":      s.lookups[0].Consistency,
			} {
				if !got.EqualVT(c.want) {
					t.Errorf("%s: got consistency %v, want %v", read, got, c.want)
				}
			}
		})
	}
}

func TestReads_RefuseAnUnknownConsistency(t *testing.T) {
	s := &standIn{}
	a := access.New(serve(t, s))
	unknown := access.Freshness{Consistency: access.FullyConsistent + 1}
	if _, err := a.Evaluate(t.Context(), unknown, evaluation("allowed")); err == nil {
		t.Error("Evaluate: got no error")
	}
	if _, err := a.Evaluations(t.Context(), unknown, []access.Evaluation{evaluation("allowed")}); err == nil {
		t.Error("Evaluations: got no error")
	}
	if _, err := a.Search(t.Context(), unknown, search(1)); err == nil {
		t.Error("Search: got no error")
	}
	if len(s.keys) != 0 {
		t.Errorf("SpiceDB called %d times, want 0", len(s.keys))
	}
}

func TestReads_WrapAFailure(t *testing.T) {
	client := serve(t, &standIn{err: status.Error(codes.PermissionDenied, "invalid preshared key")})
	a := access.New(client)
	_, evaluate := a.Evaluate(t.Context(), access.Freshness{}, evaluation("allowed"))
	_, evaluations := a.Evaluations(t.Context(), access.Freshness{}, []access.Evaluation{evaluation("allowed")})
	_, searched := a.Search(t.Context(), access.Freshness{}, search(1))
	for read, err := range map[string]error{"Evaluate": evaluate, "Evaluations": evaluations, "Search": searched} {
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: got %v, want PermissionDenied", read, err)
		}
	}
}

func TestEvaluate_AsksAndDecides(t *testing.T) {
	for id, want := range map[string]bool{"allowed": true, "denied": false, "conditional": false} {
		t.Run(id, func(t *testing.T) {
			s := &standIn{}
			got, err := access.New(serve(t, s)).Evaluate(t.Context(), access.Freshness{}, evaluation(id))
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if got != want {
				t.Errorf("decision: got %v, want %v", got, want)
			}
			asked := &v1.CheckPermissionRequest{
				Consistency: minimizeLatency,
				Resource:    &v1.ObjectReference{ObjectType: "document", ObjectId: id},
				Permission:  "view",
				Subject:     subject(),
			}
			if len(s.checks) != 1 || !s.checks[0].EqualVT(asked) {
				t.Errorf("SpiceDB got %v, want one %v", s.checks, asked)
			}
		})
	}
}

func TestEvaluations_SplitsPastTheCap(t *testing.T) {
	const batch = spicedb.EvaluationBatch
	cases := map[string]struct {
		count   int
		batches []int
	}{
		"one":          {1, []int{1}},
		"at the cap":   {batch, []int{batch}},
		"one past":     {batch + 1, []int{batch, 1}},
		"three at cap": {3 * batch, []int{batch, batch, batch}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			evaluations := make([]access.Evaluation, c.count)
			want := make([]bool, c.count)
			for i := range evaluations {
				want[i] = i%3 == 0 || i%7 == 0
				id := fmt.Sprint("denied-", i)
				if want[i] {
					id = fmt.Sprint("allowed-", i)
				}
				evaluations[i] = evaluation(id)
			}
			s := &standIn{}
			got, err := access.New(serve(t, s)).Evaluations(t.Context(), access.AtLeast("written"), evaluations)
			if err != nil {
				t.Fatalf("Evaluations: %v", err)
			}
			if !slices.Equal(got, want) {
				t.Error("decisions are not in request order")
			}
			var sizes []int
			asked := 0
			for i, request := range s.bulks {
				sizes = append(sizes, len(request.Items))
				consistency := atExactSnapshot("checked-1")
				if i == 0 {
					consistency = atLeastAsFresh("written")
				}
				if !request.Consistency.EqualVT(consistency) {
					t.Errorf("batch %d: got consistency %v, want %v", i, request.Consistency, consistency)
				}
				for _, item := range request.Items {
					expected := &v1.CheckBulkPermissionsRequestItem{
						Resource:   &v1.ObjectReference{ObjectType: "document", ObjectId: evaluations[asked].Resource.ID},
						Permission: "view",
						Subject:    subject(),
					}
					if !item.EqualVT(expected) {
						t.Fatalf("batch %d: got item %v, want %v", i, item, expected)
					}
					asked++
				}
			}
			if !slices.Equal(sizes, c.batches) {
				t.Errorf("batches: got %v, want %v", sizes, c.batches)
			}
		})
	}
}

func TestEvaluations_FailsWhenOneEvaluationDoes(t *testing.T) {
	unknown := &rpcstatus.Status{Code: int32(codes.FailedPrecondition), Message: "unknown permission"}
	client := serve(t, &standIn{failures: map[string]*rpcstatus.Status{"unknown": unknown}})
	_, err := access.New(client).Evaluations(t.Context(), access.Freshness{}, []access.Evaluation{evaluation("allowed"), evaluation("unknown")})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("got %v, want FailedPrecondition", err)
	}
}

func TestEvaluations_FailsOnAMiscountedBatch(t *testing.T) {
	s := &standIn{dropPairs: 1}
	evaluations := slices.Repeat([]access.Evaluation{evaluation("allowed")}, spicedb.EvaluationBatch+1)
	if _, err := access.New(serve(t, s)).Evaluations(t.Context(), access.Freshness{}, evaluations); err == nil {
		t.Error("got no error for a batch one answer short")
	}
	if len(s.bulks) != 1 {
		t.Errorf("SpiceDB got %d batches, want 1", len(s.bulks))
	}
}

func TestSearch_PagesAlongTheCursor(t *testing.T) {
	conditional := found("c")
	conditional.Permissionship = v1.LookupPermissionship_LOOKUP_PERMISSIONSHIP_CONDITIONAL_PERMISSION
	s := &standIn{found: []*v1.LookupResourcesResponse{found("a"), found("b"), conditional, found("d"), found("e")}}
	a := access.New(serve(t, s))
	query := search(2)
	for i, want := range [][]string{{"a", "b"}, {"d"}, {"e"}} {
		page, err := a.Search(t.Context(), access.Freshness{}, query)
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		if !slices.Equal(page.IDs, want) {
			t.Errorf("page %d: got %v, want %v", i, page.IDs, want)
		}
		query.Token = page.Token
	}
	if query.Token != "" {
		t.Errorf("last page: got token %q, want none", query.Token)
	}
	for i, cursor := range []*v1.Cursor{nil, {Token: "after-b"}, {Token: "after-d"}} {
		want := &v1.LookupResourcesRequest{
			Consistency:        minimizeLatency,
			ResourceObjectType: "document",
			Permission:         "view",
			Subject:            subject(),
			OptionalLimit:      2,
			OptionalCursor:     cursor,
		}
		if !s.lookups[i].EqualVT(want) {
			t.Errorf("page %d: SpiceDB got %v, want %v", i, s.lookups[i], want)
		}
	}
}

func TestSearch_FailsOnAFullPageWithoutACursor(t *testing.T) {
	last := found("a")
	last.AfterResultCursor = nil
	client := serve(t, &standIn{found: []*v1.LookupResourcesResponse{last}})
	if _, err := access.New(client).Search(t.Context(), access.Freshness{}, search(1)); err == nil {
		t.Error("got no error for a search that can't continue")
	}
}
