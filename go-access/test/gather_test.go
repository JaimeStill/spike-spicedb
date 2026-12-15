package access_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

type scripted struct {
	pages    [][]string
	fail     error
	searches []searchCall
}

func (s *scripted) Evaluate(context.Context, access.Freshness, access.Evaluation) (bool, error) {
	return false, errors.New("not scripted")
}

func (s *scripted) Evaluations(context.Context, access.Freshness, []access.Evaluation) ([]bool, error) {
	return nil, errors.New("not scripted")
}

func (s *scripted) Search(_ context.Context, freshness access.Freshness, search access.Search) (access.Page, error) {
	s.searches = append(s.searches, searchCall{freshness: freshness, search: search})
	n := len(s.searches) - 1
	if s.fail != nil && n == len(s.pages) {
		return access.Page{}, s.fail
	}
	page := access.Page{IDs: s.pages[n]}
	if n+1 < len(s.pages) || s.fail != nil {
		page.Token = "cursor-" + strconv.Itoa(n+1)
	}
	return page, nil
}

func (s *scripted) Limits() access.Limits {
	return access.Limits{MaxSearch: maxSearch}
}

func TestGather_FollowsTheTokenAtOneLimit(t *testing.T) {
	s := &scripted{pages: [][]string{{"c", "a"}, {"d"}, {"b"}}}
	freshness := access.AtLeast("zed")
	q := search()
	q.Token = "ignored"
	got, err := access.New(s).Gather(t.Context(), freshness, q, 10)
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if want := []string{"a", "b", "c", "d"}; !slices.Equal(got, want) {
		t.Errorf("ids: got %v, want %v", got, want)
	}
	if len(s.searches) != 3 {
		t.Fatalf("provider called %d times, want 3", len(s.searches))
	}
	for i, call := range s.searches {
		want := search()
		if i > 0 {
			want.Token = "cursor-" + strconv.Itoa(i)
		}
		if call.search != want {
			t.Errorf("call %d: provider got %+v, want %+v", i, call.search, want)
		}
		if call.freshness != freshness {
			t.Errorf("call %d: provider got freshness %+v, want %+v", i, call.freshness, freshness)
		}
	}
}

func TestGather_ReturnsADuplicateOnce(t *testing.T) {
	s := &scripted{pages: [][]string{{"a", "b"}, {"b", "c"}, {"a"}}}
	got, err := access.New(s).Gather(t.Context(), access.Freshness{}, search(), 10)
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("ids: got %v, want %v", got, want)
	}
}

func TestGather_RefusesPastTheCap(t *testing.T) {
	s := &scripted{pages: [][]string{{"a", "b"}, {"c", "d"}, {"e"}}}
	got, err := access.New(s).Gather(t.Context(), access.Freshness{}, search(), 3)
	if !errors.Is(err, access.ErrOverCap) {
		t.Errorf("got %v, %v, want ErrOverCap", got, err)
	}
	if len(s.searches) != 2 {
		t.Errorf("provider called %d times, want 2", len(s.searches))
	}
}

func TestGather_ReturnsTheWholeSetAtTheCap(t *testing.T) {
	s := &scripted{pages: [][]string{{"a", "b"}, {"b", "c"}, {"c", "a"}}}
	got, err := access.New(s).Gather(t.Context(), access.Freshness{}, search(), 3)
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("ids: got %v, want %v", got, want)
	}
	if len(s.searches) != 3 {
		t.Errorf("provider called %d times, want 3", len(s.searches))
	}
}

func TestGather_WrapsAProviderError(t *testing.T) {
	failure := errors.New("provider down")
	s := &scripted{pages: [][]string{{"a"}}, fail: failure}
	_, err := access.New(s).Gather(t.Context(), access.Freshness{}, search(), 10)
	if !errors.Is(err, failure) {
		t.Errorf("got %v, want it to wrap %v", err, failure)
	}
	if err == failure {
		t.Errorf("got the provider's error unwrapped")
	}
}

func TestGather_RefusesACapBelowOne(t *testing.T) {
	for _, most := range []int{-1, 0} {
		s := &scripted{pages: [][]string{{"a"}}}
		if _, err := access.New(s).Gather(t.Context(), access.Freshness{}, search(), most); err == nil {
			t.Errorf("cap %d: got no error", most)
		}
		if len(s.searches) != 0 {
			t.Errorf("cap %d: provider called %d times, want 0", most, len(s.searches))
		}
	}
}

func TestGather_RefusesALimitOutOfRange(t *testing.T) {
	s := &scripted{pages: [][]string{{"a"}}}
	q := search()
	q.Limit = 0
	_, err := access.New(s).Gather(t.Context(), access.Freshness{}, q, 10)
	if !errors.Is(err, access.ErrLimit) {
		t.Errorf("got %v, want ErrLimit", err)
	}
	if len(s.searches) != 0 {
		t.Errorf("provider called %d times, want 0", len(s.searches))
	}
}
