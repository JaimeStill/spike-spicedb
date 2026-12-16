package service_test

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	module   = "github.com/JaimeStill/spike-spicedb"
	root     = module + "/internal/service"
	provider = module + "/go-access/spicedb"
)

var behindTheProvider = []string{provider, "github.com/authzed", "google.golang.org/grpc"}

func importGraph(t *testing.T, of string) map[string][]string {
	t.Helper()
	list := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json=ImportPath,Deps", of)
	var stderr strings.Builder
	list.Stderr = &stderr
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}
	reached := map[string][]string{}
	for decoder := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p struct {
			ImportPath string
			Deps       []string
		}
		err := decoder.Decode(&p)
		if errors.Is(err, io.EOF) {
			return reached
		}
		if err != nil {
			t.Fatalf("decode go list's output: %v", err)
		}
		reached[p.ImportPath] = p.Deps
	}
}

func within(pkg, path string) bool {
	return pkg == path || strings.HasPrefix(pkg, path+"/")
}

func reaches(deps []string, path string) bool {
	return slices.ContainsFunc(deps, func(pkg string) bool { return within(pkg, path) })
}

func TestOnlyTheCompositionRootReachesSpiceDB(t *testing.T) {
	graph := importGraph(t, root)
	for _, path := range behindTheProvider {
		if !reaches(graph[root], path) {
			t.Errorf("the composition root doesn't reach %s, so this test can't find it below", path)
		}
	}
	var below []string
	for pkg, deps := range graph {
		if !within(pkg, module) || pkg == root || within(pkg, provider) {
			continue
		}
		below = append(below, pkg)
		for _, path := range behindTheProvider {
			if reaches(deps, path) {
				t.Errorf("%s reaches %s", pkg, path)
			}
		}
	}
	for _, name := range []string{"changes", "groups", "identity", "items", "lists", "relay", "settings", "sharing", "sweeper", "tree"} {
		if !slices.Contains(below, module+"/internal/"+name) {
			t.Errorf("the search never read internal/%s; it read %v", name, below)
		}
	}
}
