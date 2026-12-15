package access_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const maxSearch = 100

type searchCall struct {
	freshness access.Freshness
	search    access.Search
}

type stub struct {
	evaluations [][]access.Evaluation
	evaluated   []access.Freshness
	searches    []searchCall
	next        string
	err         error
	short       bool
}

func (s *stub) Evaluate(_ context.Context, freshness access.Freshness, evaluation access.Evaluation) (bool, error) {
	s.evaluated = append(s.evaluated, freshness)
	return evaluation.Resource.ID == "allowed", s.err
}

func (s *stub) Evaluations(_ context.Context, freshness access.Freshness, evaluations []access.Evaluation) ([]bool, error) {
	s.evaluations = append(s.evaluations, evaluations)
	s.evaluated = append(s.evaluated, freshness)
	if s.err != nil {
		return nil, s.err
	}
	decisions := make([]bool, len(evaluations))
	for i, e := range evaluations {
		decisions[i] = e.Resource.ID == "allowed"
	}
	if s.short {
		decisions = decisions[1:]
	}
	return decisions, nil
}

func (s *stub) Search(_ context.Context, freshness access.Freshness, search access.Search) (access.Page, error) {
	s.searches = append(s.searches, searchCall{freshness: freshness, search: search})
	if s.err != nil {
		return access.Page{}, s.err
	}
	return access.Page{IDs: []string{"a", "b"}, Token: s.next}, nil
}

func (s *stub) Limits() access.Limits {
	return access.Limits{MaxSearch: maxSearch}
}

func (s *stub) calls() int {
	return len(s.evaluated) + len(s.searches)
}

func evaluation(id string) access.Evaluation {
	return access.Evaluation{
		Subject:  access.Subject{Type: "user", ID: "ana"},
		Action:   access.Action{Name: "view"},
		Resource: access.Resource{Type: "document", ID: id},
	}
}

func search() access.Search {
	return access.Search{
		Subject:      access.Subject{Type: "group", ID: "eng", Relation: "member"},
		Action:       access.Action{Name: "view"},
		ResourceType: "document",
		Limit:        10,
	}
}

func TestEvaluate_ReturnsTheDecision(t *testing.T) {
	a := access.New(&stub{})
	for id, want := range map[string]bool{"allowed": true, "denied": false} {
		got, err := a.Evaluate(t.Context(), access.Freshness{}, evaluation(id))
		if err != nil {
			t.Fatalf("Evaluate %s: %v", id, err)
		}
		if got != want {
			t.Errorf("Evaluate %s: got %v, want %v", id, got, want)
		}
	}
}

func TestEvaluations_RefusesNone(t *testing.T) {
	s := &stub{}
	a := access.New(s)
	for _, evaluations := range [][]access.Evaluation{nil, {}} {
		_, err := a.Evaluations(t.Context(), access.Freshness{}, evaluations)
		if !errors.Is(err, access.ErrNoEvaluations) {
			t.Errorf("Evaluations(%v): got %v, want ErrNoEvaluations", evaluations, err)
		}
	}
	if s.calls() != 0 {
		t.Errorf("provider called %d times, want 0", s.calls())
	}
}

func TestEvaluations_DecidesInRequestOrder(t *testing.T) {
	s := &stub{}
	a := access.New(s)
	requests := []access.Evaluation{evaluation("denied"), evaluation("allowed"), evaluation("allowed"), evaluation("denied")}
	got, err := a.Evaluations(t.Context(), access.Freshness{}, requests)
	if err != nil {
		t.Fatalf("Evaluations: %v", err)
	}
	if want := []bool{false, true, true, false}; !slices.Equal(got, want) {
		t.Errorf("Evaluations: got %v, want %v", got, want)
	}
	if len(s.evaluations) != 1 || !slices.Equal(s.evaluations[0], requests) {
		t.Errorf("provider got %v, want one call with %v", s.evaluations, requests)
	}
}

func TestEvaluations_RefusesAMiscountFromTheProvider(t *testing.T) {
	a := access.New(&stub{short: true})
	if _, err := a.Evaluations(t.Context(), access.Freshness{}, []access.Evaluation{evaluation("allowed"), evaluation("denied")}); err == nil {
		t.Error("Evaluations: got no error for one decision to two evaluations")
	}
}

func TestReads_WrapAProviderError(t *testing.T) {
	failure := errors.New("engine down")
	reads := map[string]func(*access.Authority) error{
		"Evaluate": func(a *access.Authority) error {
			_, err := a.Evaluate(t.Context(), access.Freshness{}, evaluation("allowed"))
			return err
		},
		"Evaluations": func(a *access.Authority) error {
			_, err := a.Evaluations(t.Context(), access.Freshness{}, []access.Evaluation{evaluation("allowed")})
			return err
		},
		"Search": func(a *access.Authority) error {
			_, err := a.Search(t.Context(), access.Freshness{}, search())
			return err
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			err := read(access.New(&stub{err: failure}))
			if !errors.Is(err, failure) {
				t.Fatalf("got %v, want it to wrap %v", err, failure)
			}
			if err == failure {
				t.Errorf("got the provider's error bare, want it wrapped")
			}
		})
	}
}

func TestEvaluate_PassesTheFreshness(t *testing.T) {
	cases := map[string]struct {
		freshness access.Freshness
		want      access.Freshness
	}{
		"zero value": {access.Freshness{}, access.Freshness{Consistency: access.Fastest}},
		"AtLeast":    {access.AtLeast("t1"), access.Freshness{Consistency: access.AtLeastAsFresh, Token: "t1"}},
		"Consistent": {access.Consistent(), access.Freshness{Consistency: access.FullyConsistent}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := &stub{}
			if _, err := access.New(s).Evaluate(t.Context(), c.freshness, evaluation("allowed")); err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if len(s.evaluated) != 1 || s.evaluated[0] != c.want {
				t.Errorf("provider got %+v, want %+v", s.evaluated, c.want)
			}
		})
	}
}

func TestSearch_RefusesALimitOutOfRange(t *testing.T) {
	for _, limit := range []int{-1, 0, maxSearch + 1} {
		s := &stub{}
		q := search()
		q.Limit = limit
		_, err := access.New(s).Search(t.Context(), access.Freshness{}, q)
		if !errors.Is(err, access.ErrLimit) {
			t.Errorf("limit %d: got %v, want ErrLimit", limit, err)
		}
		if s.calls() != 0 {
			t.Errorf("limit %d: provider called %d times, want 0", limit, s.calls())
		}
	}
}

func TestSearch_AcceptsTheLimitBounds(t *testing.T) {
	for _, limit := range []int{1, maxSearch} {
		s := &stub{}
		q := search()
		q.Limit = limit
		if _, err := access.New(s).Search(t.Context(), access.Freshness{}, q); err != nil {
			t.Errorf("limit %d: %v", limit, err)
		}
		if len(s.searches) != 1 || s.searches[0].search.Limit != limit {
			t.Errorf("limit %d: provider got %+v", limit, s.searches)
		}
	}
}

func TestSearch_ContinuesWithTheProviderToken(t *testing.T) {
	s := &stub{next: "provider-cursor"}
	a := access.New(s)
	freshness := access.AtLeast("zed")
	first, err := a.Search(t.Context(), freshness, search())
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if first.Token == "" || first.Token == s.next {
		t.Fatalf("first page token: got %q, want the Authority's own", first.Token)
	}
	if s.searches[0].search.Token != "" {
		t.Errorf("first page: provider got token %q, want none", s.searches[0].search.Token)
	}
	q := search()
	q.Token = first.Token
	if _, err := a.Search(t.Context(), freshness, q); err != nil {
		t.Fatalf("second page: %v", err)
	}
	if got := s.searches[1].search.Token; got != "provider-cursor" {
		t.Errorf("second page: provider got token %q, want %q", got, "provider-cursor")
	}
	if got := s.searches[1].freshness; got != freshness {
		t.Errorf("second page: provider got freshness %+v, want %+v", got, freshness)
	}
}

func TestSearch_EndsWithAnEmptyToken(t *testing.T) {
	page, err := access.New(&stub{}).Search(t.Context(), access.Freshness{}, search())
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if page.Token != "" {
		t.Errorf("last page token: got %q, want empty", page.Token)
	}
	if !slices.Equal(page.IDs, []string{"a", "b"}) {
		t.Errorf("ids: got %v", page.IDs)
	}
}

func TestSearch_RefusesAChangedContinuation(t *testing.T) {
	changes := map[string]func(*access.Search, *access.Freshness){
		"subject type":     func(q *access.Search, _ *access.Freshness) { q.Subject.Type = "user" },
		"subject id":       func(q *access.Search, _ *access.Freshness) { q.Subject.ID = "ops" },
		"subject relation": func(q *access.Search, _ *access.Freshness) { q.Subject.Relation = "" },
		"action":           func(q *access.Search, _ *access.Freshness) { q.Action.Name = "edit" },
		"resource type":    func(q *access.Search, _ *access.Freshness) { q.ResourceType = "folder" },
		"limit":            func(q *access.Search, _ *access.Freshness) { q.Limit = 11 },
		"freshness choice": func(_ *access.Search, f *access.Freshness) { *f = access.Consistent() },
		"freshness token":  func(_ *access.Search, f *access.Freshness) { *f = access.AtLeast("other") },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			s := &stub{next: "provider-cursor"}
			a := access.New(s)
			freshness := access.AtLeast("zed")
			first, err := a.Search(t.Context(), freshness, search())
			if err != nil {
				t.Fatalf("first page: %v", err)
			}
			q := search()
			q.Token = first.Token
			change(&q, &freshness)
			_, err = a.Search(t.Context(), freshness, q)
			if !errors.Is(err, access.ErrTokenMismatch) {
				t.Errorf("got %v, want ErrTokenMismatch", err)
			}
			if len(s.searches) != 1 {
				t.Errorf("provider called %d times, want 1", len(s.searches))
			}
		})
	}
}

func TestSearch_RefusesATokenItDidNotIssue(t *testing.T) {
	for _, token := range []string{"provider-cursor", "not base64!", "c2hvcnQ"} {
		s := &stub{}
		q := search()
		q.Token = token
		_, err := access.New(s).Search(t.Context(), access.Freshness{}, q)
		if !errors.Is(err, access.ErrInvalidToken) {
			t.Errorf("token %q: got %v, want ErrInvalidToken", token, err)
		}
		if s.calls() != 0 {
			t.Errorf("token %q: provider called %d times, want 0", token, s.calls())
		}
	}
}

func TestNew_PanicsOnANilReader(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New(nil) did not panic")
		}
	}()
	access.New(nil)
}
