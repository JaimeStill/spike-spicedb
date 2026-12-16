//go:build integration

package integration_test

import (
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
)

const (
	levelCap   = 32
	groupCap   = 10
	fileReach  = 46
	trials     = 200
	scanLimit  = 64
	tooManyFor = 60
)

var directoryOperations = map[string]string{
	"open":       "view",
	"create":     "edit",
	"rename":     "edit",
	"change":     "edit",
	"share":      "manage",
	"restrict":   "manage",
	"unrestrict": "manage",
	"move":       "manage",
	"delete":     "manage",

	"administer_groups": "manage",
}

var fileOperations = map[string]string{
	"open":   "view",
	"rename": "edit",
	"change": "edit",
	"share":  "manage",
	"move":   "manage",
	"delete": "manage",
}

var grants = map[string][]string{
	"viewer": {"view"},
	"editor": {"view", "edit"},
	"owner":  {"view", "edit", "manage"},
}

type chain struct {
	token     *v1.ZedToken
	member    *v1.SubjectReference
	outsider  *v1.SubjectReference
	root      *v1.ObjectReference
	directory *v1.ObjectReference
	file      *v1.ObjectReference
}

func grantThroughChain(t *testing.T, levels, groups int, relation string) chain {
	t.Helper()
	c := chain{member: user(newID()), outsider: user(newID()), root: directory(newID()), file: file(newID())}
	c.directory = c.root
	var relationships []*v1.Relationship
	for range levels {
		d := directory(newID())
		relationships = append(relationships,
			relate(d, "parent", itself(c.directory)),
			relate(d, "access_parent", itself(c.directory)))
		c.directory = d
	}
	relationships = append(relationships, relate(c.file, "parent", itself(c.directory)))
	grantee := c.member
	for range groups {
		g := newID()
		relationships = append(relationships, relate(group(g), "member", grantee))
		grantee = members(g)
	}
	relationships = append(relationships, relate(c.root, relation, grantee))
	c.token = write(t, relationships...)
	return c
}

func TestEveryOperationAtTheCaps(t *testing.T) {
	t.Parallel()
	for relation, gives := range grants {
		t.Run(relation, func(t *testing.T) {
			t.Parallel()
			c := grantThroughChain(t, levelCap, groupCap, relation)
			for resource, operations := range map[*v1.ObjectReference]map[string]string{
				c.directory: directoryOperations,
				c.file:      fileOperations,
			} {
				for operation, base := range operations {
					want := refused
					if slices.Contains(gives, base) {
						want = allowed
					}
					if got := ask(t, c.token, c.member, operation, resource); got != want {
						t.Errorf("%s on the root through %d groups, %s on the %s %d levels below: %v, want %v",
							relation, groupCap, operation, resource.ObjectType, levelCap, got, want)
					}
				}
			}
		})
	}
}

func TestDepthBoundaryOfViewingAFile(t *testing.T) {
	t.Parallel()
	for _, series := range []struct {
		name  string
		fixed int
		shape func(n int) (levels, groups int)
	}{
		{"levels, 1 group", 1, func(n int) (int, int) { return n, 1 }},
		{"levels, 10 groups", groupCap, func(n int) (int, int) { return n, groupCap }},
		{"groups, 1 level", 1, func(n int) (int, int) { return 1, n }},
		{"groups, 32 levels", levelCap, func(n int) (int, int) { return levelCap, n }},
	} {
		t.Run(series.name, func(t *testing.T) {
			t.Parallel()
			reach := -1
			for n := 0; ; n++ {
				if n > scanLimit {
					t.Fatalf("no depth error up to %d", scanLimit)
				}
				levels, groups := series.shape(n)
				c := grantThroughChain(t, levels, groups, "viewer")
				got := ask(t, c.token, c.member, "view", c.file)
				if got == tooDeep {
					break
				}
				if got != allowed {
					t.Fatalf("%d levels below the root, %d groups: %v before the depth limit", levels, groups, got)
				}
				reach = n
			}
			if reach < 0 {
				t.Fatal("depth exceeded at 0")
			}
			t.Logf("view on a file: allowed up to %d, depth exceeded at %d; levels below the root plus groups reach %d",
				reach, reach+1, reach+series.fixed)
			if reach+series.fixed != fileReach {
				t.Errorf("levels below the root plus groups reach %d, want %d", reach+series.fixed, fileReach)
			}
		})
	}
}

func TestDepthErrors(t *testing.T) {
	t.Parallel()
	t.Run("outside a chain too deep", func(t *testing.T) {
		t.Parallel()
		c := grantThroughChain(t, levelCap, 2*groupCap, "viewer")
		if got := ask(t, c.token, c.outsider, "view", c.file); got != tooDeep {
			t.Errorf("an outsider viewing the file: %v, want %v", got, tooDeep)
		}
	})
	t.Run("a group inside itself", func(t *testing.T) {
		t.Parallel()
		a, b, d := newID(), newID(), directory(newID())
		token := write(t,
			relate(group(a), "member", members(b)),
			relate(group(b), "member", members(a)),
			relate(d, "viewer", members(a)))
		if got := ask(t, token, user(newID()), "view", d); got != tooDeep {
			t.Errorf("an outsider viewing the directory: %v, want %v", got, tooDeep)
		}
	})
}

func TestShallowGrantBesideAChainTooDeep(t *testing.T) {
	t.Parallel()
	fresh := map[outcome]int{}
	for range trials {
		c, token := shallowGrantBesideAChainTooDeep(t)
		fresh[ask(t, token, c.outsider, "view", c.root)]++
	}
	same := map[outcome]int{}
	c, token := shallowGrantBesideAChainTooDeep(t)
	for range trials {
		same[ask(t, token, c.outsider, "view", c.root)]++
	}
	t.Logf("a direct grant beside %d nested groups, %d checks on a fresh tree each: %d allowed, %d refused, %d depth exceeded",
		tooManyFor, trials, fresh[allowed], fresh[refused], fresh[tooDeep])
	t.Logf("a direct grant beside %d nested groups, %d checks on one tree with one token: %d allowed, %d refused, %d depth exceeded",
		tooManyFor, trials, same[allowed], same[refused], same[tooDeep])
}

func shallowGrantBesideAChainTooDeep(t *testing.T) (chain, *v1.ZedToken) {
	t.Helper()
	c := grantThroughChain(t, 0, tooManyFor, "viewer")
	if got := ask(t, c.token, c.outsider, "view", c.root); got != tooDeep {
		t.Fatalf("an outsider viewing the directory before its grant: %v, want %v", got, tooDeep)
	}
	return c, write(t, relate(c.root, "viewer", c.outsider))
}
