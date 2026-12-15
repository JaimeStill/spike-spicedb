package dataset_test

import (
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/JaimeStill/spike-spicedb/internal/dataset"
)

var small = dataset.Options{Items: 2_000, Users: 50, Groups: 10, Readers: []int{1, 10, 100, 1_000}}

func generate(t *testing.T, seed uint64, opts dataset.Options) dataset.Dataset {
	t.Helper()
	d, err := dataset.New(seed, opts)
	if err != nil {
		t.Fatalf("New(%d): %v", seed, err)
	}
	return d
}

func TestTheSameSeedGivesTheSameDataset(t *testing.T) {
	a, b := generate(t, 7, small), generate(t, 7, small)
	if !reflect.DeepEqual(a, b) {
		t.Error("two datasets from seed 7 differ")
	}
	c := generate(t, 8, small)
	if reflect.DeepEqual(a.Directories, c.Directories) || reflect.DeepEqual(a.Grants, c.Grants) {
		t.Error("seeds 7 and 8 give the same directories or grants")
	}
}

func TestTheShapeFollowsTheOptions(t *testing.T) {
	d := generate(t, 1, small)
	if got := len(d.Directories) + len(d.Files); got != small.Items {
		t.Errorf("%d items, want %d", got, small.Items)
	}
	if len(d.Directories) != 200 {
		t.Errorf("%d directories, want 200", len(d.Directories))
	}
	restricted := 0
	seen := map[string]bool{"/": true}
	for _, dir := range d.Directories {
		if !seen[path.Dir(dir.Path)] {
			t.Errorf("%s comes before its parent", dir.Path)
		}
		seen[dir.Path] = true
		if level := strings.Count(dir.Path, "/"); level > 12 {
			t.Errorf("%s sits at level %d, below the default depth 12", dir.Path, level)
		}
		if dir.Restricted {
			restricted++
		}
	}
	if restricted != 10 {
		t.Errorf("%d restricted directories, want 10", restricted)
	}
	for _, f := range d.Files {
		if !seen[path.Dir(f.Path)] {
			t.Errorf("%s is in no directory", f.Path)
		}
		seen[f.Path] = true
		if _, err := uuid.Parse(f.ID); err != nil {
			t.Errorf("%s: id %q: %v", f.Path, f.ID, err)
		}
	}
	for _, g := range d.Grants {
		if !seen[g.Path] {
			t.Errorf("a grant on %s, which the tree doesn't hold", g.Path)
		}
		if !slices.Contains(dataset.Relations, g.Relation) {
			t.Errorf("a grant of %q", g.Relation)
		}
		if (g.Subject.User == "") == (g.Subject.Group == "") {
			t.Errorf("a grant on %s to %+v, which names not exactly one subject", g.Path, g.Subject)
		}
	}
	if len(d.Users) != small.Users {
		t.Errorf("%d users, want %d", len(d.Users), small.Users)
	}
}

func TestTheNamedReadersHoldTheirGrants(t *testing.T) {
	d := generate(t, 3, small)
	if len(d.Readers) != len(small.Readers) {
		t.Fatalf("%d named readers, want %d", len(d.Readers), len(small.Readers))
	}
	members := map[string][]string{}
	for _, g := range d.Groups {
		for _, u := range g.Users {
			members[u] = append(members[u], g.ID)
		}
		for _, inner := range g.Groups {
			members[inner] = append(members[inner], g.ID)
		}
	}
	nested := 0
	for i, r := range append(slices.Clone(d.Readers), d.RootReader) {
		var holds []dataset.Grant
		for _, g := range d.Grants {
			if g.Subject == r.Subject {
				holds = append(holds, g)
			}
		}
		if len(holds) != r.Grants {
			t.Errorf("%s: %d grants, want %d", r.Name, len(holds), r.Grants)
		}
		if i < len(small.Readers) && r.Grants != small.Readers[i] {
			t.Errorf("%s: holds %d, want %d", r.Name, r.Grants, small.Readers[i])
		}
		var chain []string
		at := r.User
		for len(members[at]) == 1 {
			at = members[at][0]
			chain = append(chain, at)
		}
		if len(members[at]) > 1 {
			t.Errorf("%s: %s is in %d groups, want a single chain", r.Name, at, len(members[at]))
		}
		if !slices.Equal(chain, r.Through) {
			t.Errorf("%s: groups %q, want %q", r.Name, chain, r.Through)
		}
		if len(r.Through) > 0 {
			nested++
			if r.Subject.Group != r.Through[len(r.Through)-1] {
				t.Errorf("%s: grants to %+v, not the outermost of its groups", r.Name, r.Subject)
			}
		} else if r.Subject.User != r.User {
			t.Errorf("%s: grants to %+v, not itself", r.Name, r.Subject)
		}
	}
	if nested == 0 {
		t.Error("no named reader's grants come through nested groups")
	}
	var onRoot []dataset.Grant
	for _, g := range d.Grants {
		if g.Path == "/" {
			onRoot = append(onRoot, g)
		}
	}
	want := []dataset.Grant{{Path: "/", Relation: "viewer", Subject: dataset.Subject{User: d.RootReader.User}}}
	if !reflect.DeepEqual(onRoot, want) {
		t.Errorf("grants on the root %+v, want the root reader's viewer alone", onRoot)
	}
}

func TestTheDefaultsHoldEveryNamedReader(t *testing.T) {
	d := generate(t, 1, dataset.Options{})
	if got := len(d.Directories) + len(d.Files); got != 100_000 {
		t.Errorf("%d items, want 100,000", got)
	}
	var counts []int
	for _, r := range d.Readers {
		counts = append(counts, r.Grants)
	}
	if want := []int{1, 100, 1_000, 10_000}; !slices.Equal(counts, want) {
		t.Errorf("named readers hold %v grants, want %v", counts, want)
	}
}

func TestOptionsBeyondTheTreeAreRefused(t *testing.T) {
	for name, opts := range map[string]dataset.Options{
		"a reader with more grants than items": {Items: 100, Readers: []int{101}},
		"more restricted than directories":     {Items: 100, Restricted: 11},
		"deeper than the cap":                  {Depth: dataset.MaxDepth + 1},
		"a negative count":                     {Users: -1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := dataset.New(1, opts); err == nil || !strings.HasPrefix(err.Error(), "dataset: ") {
				t.Errorf("error %v, want one from dataset", err)
			}
		})
	}
}
