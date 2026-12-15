//go:build integration

package integration_test

import (
	"maps"
	"path"
	"slices"
	"testing"

	"github.com/JaimeStill/spike-spicedb/internal/dataset"
)

const (
	suiteSeed  = 20261215
	sampleSize = 20
)

var suiteData = dataset.Options{Items: 2_000, Users: 50, Groups: 10, Readers: []int{1, 10, 100, 1_000}}

func TestLoadingASeedTwiceConverges(t *testing.T) {
	t.Parallel()
	d, err := dataset.New(suiteSeed, suiteData)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	first, err := d.Load(t.Context(), records, authority, dataset.LoadOptions{})
	if err != nil {
		t.Fatalf("the first load: %v", err)
	}
	second, err := d.Load(t.Context(), records, authority, dataset.LoadOptions{})
	if err != nil {
		t.Fatalf("the second load: %v", err)
	}
	if first.Touched || !second.Touched {
		t.Errorf("the first load touched: %v, the second: %v; want an import, then a touch", first.Touched, second.Touched)
	}
	if !maps.Equal(first.Directories, second.Directories) {
		t.Error("the two loads gave the directories different ids")
	}
	if got, want := len(second.Directories), len(d.Directories)+1; got != want {
		t.Errorf("%d directories by path, want %d", got, want)
	}

	recorded, err := records.Restricted(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var restricted, inheriting []string
	closed := map[string]bool{}
	for _, dir := range d.Directories {
		id := second.Directories[dir.Path]
		if slices.Contains(recorded, id) != dir.Restricted {
			t.Errorf("%s: PostgreSQL records it restricted: %v, want %v", dir.Path, !dir.Restricted, dir.Restricted)
		}
		closed[dir.Path] = dir.Restricted || closed[path.Dir(dir.Path)]
		switch {
		case dir.Restricted:
			restricted = append(restricted, id)
		case !closed[dir.Path] && len(inheriting) < sampleSize:
			inheriting = append(inheriting, id)
		}
	}
	if len(restricted) == 0 || len(inheriting) == 0 {
		t.Fatalf("%d restricted and %d open inheriting directories; the suite's data needs both", len(restricted), len(inheriting))
	}
	reader := party{d.RootReader.Name, user(d.RootReader.User)}
	t.Run("the root's viewer is refused in every restricted directory", func(t *testing.T) {
		for _, id := range restricted {
			expect(t, second.Token, reader, "view", refused, directory(id))
		}
	})
	t.Run("and allowed in inheriting directories with nothing restricted above them", func(t *testing.T) {
		for _, id := range inheriting {
			expect(t, second.Token, reader, "view", allowed, directory(id))
		}
	})
	t.Run("each named reader is allowed on what it was granted", func(t *testing.T) {
		files := map[string]string{}
		for _, f := range d.Files {
			files[f.Path] = f.ID
		}
		for _, r := range d.Readers {
			checked := 0
			for _, g := range d.Grants {
				if g.Subject != r.Subject || checked == sampleSize {
					continue
				}
				checked++
				if id, ok := files[g.Path]; ok {
					expect(t, second.Token, party{r.Name, user(r.User)}, "view", allowed, file(id))
				} else {
					expect(t, second.Token, party{r.Name, user(r.User)}, "view", allowed, directory(second.Directories[g.Path]))
				}
			}
		}
	})
}
