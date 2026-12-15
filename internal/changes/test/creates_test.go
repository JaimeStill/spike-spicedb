package changes_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type created struct {
	id, parentID, name string
	token              string
}

var creates = []struct {
	name  string
	run   func(*changes.Service, context.Context, int64) (created, error)
	steps []string
	event string
	want  created
}{
	{
		name: "a directory",
		run: func(s *changes.Service, ctx context.Context, version int64) (created, error) {
			d, token, err := s.CreateDirectory(ctx, parentID, version, "audits")
			c := created{id: d.ID, name: d.Name, token: token}
			if d.ParentID != nil {
				c.parentID = *d.ParentID
			}
			return c, err
		},
		steps: []string{lockTree, holdDirectory, readLevel, createDirectory, recordEvent},
		event: "spike.directory.changed",
		want:  created{childID, parentID, "audits", "written"},
	},
	{
		name: "a file",
		run: func(s *changes.Service, ctx context.Context, version int64) (created, error) {
			f, token, err := s.CreateFile(ctx, parentID, version, "plan.md", "text/markdown")
			return created{f.ID, f.DirectoryID, f.Name, token}, err
		},
		steps: []string{holdDirectory, createFile, recordEvent},
		event: "spike.file.changed",
		want:  created{fileID, parentID, "plan.md", "written"},
	},
}

func TestACreateCommitsWithItsEventThenIsApplied(t *testing.T) {
	for _, c := range creates {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			got, err := c.run(f.service, t.Context(), readVersion)
			if err != nil || got != c.want {
				t.Fatalf("%+v, %v, want %+v", got, err, c.want)
			}
			if want := slices.Concat([]string{"begin"}, c.steps, []string{"commit", apply}); !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			change := accesspg.Change{Item: access.Resource{Type: map[string]string{childID: "directory", fileID: "file"}[c.want.id], ID: c.want.id}}
			if want := []accesspg.Change{change}; !reflect.DeepEqual(f.applier.changes, want) {
				t.Errorf("applied %+v, want %+v", f.applier.changes, want)
			}
			if len(f.sink.events) != 1 {
				t.Fatalf("%d events, want 1", len(f.sink.events))
			}
			e := f.sink.events[0]
			var recorded accesspg.Change
			if err := json.Unmarshal(e.Data, &recorded); err != nil {
				t.Fatal(err)
			}
			if e.Type != c.event || e.Subject != c.want.id || !reflect.DeepEqual(recorded, change) {
				t.Errorf("event %s about %s holds %+v, want %s about %s holding %+v", e.Type, e.Subject, recorded, c.event, c.want.id, change)
			}
		})
	}
}

func TestACreateThatDoesNotCommitIsNotApplied(t *testing.T) {
	for _, c := range creates {
		for i, failing := range append(slices.Clone(c.steps), "commit") {
			t.Run(c.name+" fails to "+failing, func(t *testing.T) {
				f := newFixture(t)
				f.failing = failing
				want := slices.Concat([]string{"begin"}, c.steps[:min(i+1, len(c.steps))], []string{"rollback"})
				if failing == "commit" {
					f.log.FailCommit = errors.New("commit failed")
					want[len(want)-1] = "commit"
				}
				got, err := c.run(f.service, t.Context(), readVersion)
				if err == nil || errors.Is(err, changes.ErrNotApplied) || got != (created{}) {
					t.Errorf("%+v, %v, want nothing and an error other than ErrNotApplied", got, err)
				}
				if uncertain := errors.Is(err, changes.ErrUncertain); uncertain != (failing == "commit") {
					t.Errorf("%v matches ErrUncertain: %v, want that of a failed commit alone", err, uncertain)
				}
				if !slices.Equal(f.steps(), want) {
					t.Errorf("steps %q, want %q", f.steps(), want)
				}
			})
		}
	}
}

func TestACreateNotYetAppliedNamesItsItem(t *testing.T) {
	for _, c := range creates {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.applier.err = errApply
			got, err := c.run(f.service, t.Context(), readVersion)
			if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, errApply) {
				t.Errorf("error %v, want ErrNotApplied wrapping %v", err, errApply)
			}
			want := c.want
			want.token = ""
			if got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
		})
	}
}

func TestACreateInAStaleDirectoryRecordsNothing(t *testing.T) {
	for _, c := range creates {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if got, err := c.run(f.service, t.Context(), readVersion-1); !errors.Is(err, tree.ErrStale) || got != (created{}) {
				t.Errorf("%+v, %v, want nothing and tree.ErrStale", got, err)
			}
			if slices.Contains(f.steps(), recordEvent) || slices.Contains(f.steps(), "commit") {
				t.Errorf("steps %q, want no event and no commit", f.steps())
			}
		})
	}
}

func TestTheLevelLimitRefusesADirectoryBelowItAndNoFile(t *testing.T) {
	for _, c := range []struct {
		name         string
		limit, above int
		refused      bool
	}{
		{"the default, at its edge", 0, 31, false},
		{"the default, past it", 0, 32, true},
		{"a lower limit, at its edge", 2, 1, false},
		{"a lower limit, past it", 2, 2, true},
		{"a limit lowered below the tree", 2, 9, true},
		{"the least limit, in the root", 1, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			service := changes.New(f.db, &records{journal: f.journal, level: c.above}, newRecorder(f.sink), f.applier, changes.Options{LevelLimit: c.limit})
			_, _, err := service.CreateDirectory(t.Context(), parentID, readVersion, "audits")
			if c.refused != errors.Is(err, changes.ErrTooDeep) || !c.refused && err != nil {
				t.Errorf("a directory at level %d: %v, want it refused as ErrTooDeep: %v", c.above+1, err, c.refused)
			}
			if c.refused && (len(f.sink.events) != 0 || slices.Contains(f.steps(), createDirectory)) {
				t.Errorf("a refused directory left %d events after %q", len(f.sink.events), f.steps())
			}
			if _, _, err := service.CreateFile(t.Context(), parentID, readVersion, "plan.md", "text/markdown"); err != nil {
				t.Errorf("a file in a directory at level %d: %v", c.above, err)
			}
		})
	}
}

func TestALevelLimitOutOfItsRangePanics(t *testing.T) {
	f := newFixture(t)
	for _, limit := range []int{-1, changes.MaxLevelLimit + 1} {
		func() {
			defer func() {
				if got, want := recover(), "changes: New requires an Options.LevelLimit from 1 to 32"; got != want {
					t.Errorf("a limit of %d: panic %v, want %q", limit, got, want)
				}
			}()
			changes.New(f.db, &records{}, newRecorder(f.sink), f.applier, changes.Options{LevelLimit: limit})
		}()
	}
}

func TestACreateDeletedBeforeItsApplyIsNotFound(t *testing.T) {
	for _, c := range creates {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.applier.token = ""
			if got, err := c.run(f.service, t.Context(), readVersion); !errors.Is(err, blobfs.ErrNotFound) || got != (created{}) {
				t.Errorf("%+v, %v, want nothing and blobfs.ErrNotFound", got, err)
			}
		})
	}
}
