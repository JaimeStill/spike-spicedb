package sharing_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

var (
	staffResource = sharing.GroupResource("staff")

	inStaff = []access.Subject{members("engineering"), user("nora"), user("omar"), user("pia"), user("quinn")}
)

func staffing() []access.Relationship {
	all := []access.Relationship{relate(sharing.GroupResource("sales"), "member", user("stranger"))}
	for _, m := range inStaff {
		all = append(all, relate(staffResource, "member", m))
	}
	return all
}

func TestAMemberListHoldsEveryDirectMemberAtEveryPageSize(t *testing.T) {
	for most := 1; most <= 3; most++ {
		for size := 1; size <= len(inStaff)+1; size++ {
			t.Run(fmt.Sprintf("%d a page, %d a read", size, most), func(t *testing.T) {
				e := &engine{held: staffing(), most: most}
				s, recorder := newService(t, e)
				var got []access.Subject
				page := sharing.MemberPage{Size: size}
				for pages := 1; ; pages++ {
					list, err := s.Members(t.Context(), "staff", page)
					if err != nil {
						t.Fatal(err)
					}
					got = append(got, list.Members...)
					if last := len(got) == len(inStaff); last != (list.Next == "") || !last && len(list.Members) != size {
						t.Fatalf("page %d has %d members and the cursor %q after %d of %d", pages, len(list.Members), list.Next, len(got), len(inStaff))
					}
					if page.After = list.Next; page.After == "" {
						break
					}
				}
				if !slices.Equal(got, inStaff) {
					t.Errorf("the members are %+v, want %+v", got, inStaff)
				}
				for i, f := range e.freshness {
					if f != access.Consistent() || e.asked[i].Resource != staffResource || e.asked[i].Relation != "member" {
						t.Errorf("read %+v at %+v, want the group's members fully consistent", e.asked[i], f)
					}
				}
				if calls := recorder.Calls(); len(calls) != 0 {
					t.Errorf("PostgreSQL was sent %+v", calls)
				}
			})
		}
	}
}

func TestAMemberListReportsWhyItFailed(t *testing.T) {
	down := errors.New("down")
	for name, c := range map[string]struct{ fails, want error }{
		"the engine fails":                   {down, sharing.ErrUnanswered},
		"the engine refuses its cursor":      {access.ErrInvalidToken, sharing.ErrCursor},
		"the engine refuses another group's": {access.ErrTokenMismatch, sharing.ErrCursor},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newService(t, &engine{err: c.fails})
			if _, err := s.Members(t.Context(), "staff", sharing.MemberPage{Size: 1}); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}

func TestTheLogRequiresTheNewestMembershipAlone(t *testing.T) {
	for name, c := range map[string]struct {
		newest []logged
		want   []access.Operation
	}{
		"a member":            {[]logged{{"nora", sharing.RoleMember}}, []access.Operation{access.Touch}},
		"removed":             {[]logged{{"nora", sharing.NoRole}}, []access.Operation{access.Delete}},
		"never changed by it": {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newService(t, &engine{})
			got, err := s.Required(t.Context(), session(t, newest(c.newest...)), staffResource, user("nora"))
			if err != nil {
				t.Fatal(err)
			}
			var want []access.Update
			for _, operation := range c.want {
				want = append(want, access.Update{Operation: operation, Relationship: relate(staffResource, "member", user("nora"))})
			}
			if !slices.Equal(got, want) {
				t.Errorf("requires %+v, want %+v", got, want)
			}
		})
	}
}

func TestAMembershipIsNoRoleOfAGrant(t *testing.T) {
	if sharing.RoleMember.Valid() {
		t.Error("a grant can give the role member")
	}
}
