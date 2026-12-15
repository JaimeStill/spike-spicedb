package changes_test

import (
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

const destinationID = "01a275db-9d2e-70a4-ac85-90dc5cc3327a"

var relocated = []struct {
	name       string
	item       access.Resource
	itemName   string
	rename     []string
	move       []string
	event      string
	leftBehind []string
}{
	{
		name: "a directory", item: child, itemName: "audits",
		rename:     []string{lockTree, moveDirectory},
		move:       []string{lockTree, holdDirectory, moveDirectory, readLevel, readHeight, recordEvent},
		event:      "spike.directory.changed",
		leftBehind: []string{"parent", "access_parent"},
	},
	{
		name: "a file", item: access.Resource{Type: "file", ID: fileID}, itemName: "plan.md",
		rename:     []string{moveFile},
		move:       []string{holdDirectory, moveFile, recordEvent},
		event:      "spike.file.changed",
		leftBehind: []string{"parent"},
	},
}

func leaving(item access.Resource, relations []string) accesspg.Change {
	change := accesspg.Change{Item: item}
	for _, relation := range relations {
		change.Left = append(change.Left, access.Relationship{Resource: item, Relation: relation, Subject: access.Subject{Type: "directory", ID: parentID}})
	}
	return change
}

func TestARenameCommitsWithNoEventAndNoApply(t *testing.T) {
	for _, c := range relocated {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			version, err := f.service.Rename(t.Context(), c.item, readVersion, "renamed")
			if err != nil || version != readVersion+1 {
				t.Fatalf("version %d, %v, want %d", version, err, readVersion+1)
			}
			if want := slices.Concat([]string{"begin"}, c.rename, []string{"commit"}); !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			if want := []relocation{{c.item.ID, readVersion, parentID, "renamed"}}; !slices.Equal(f.records.moved, want) {
				t.Errorf("moved %+v, want %+v", f.records.moved, want)
			}
		})
	}
}

func TestAMoveKeepsTheNameAndItsEventNamesWhatTheItemLeft(t *testing.T) {
	for _, c := range relocated {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			version, token, err := f.service.Move(t.Context(), c.item, readVersion, destinationID, readVersion)
			if err != nil || version != readVersion+1 || token != "written" {
				t.Fatalf("version %d and token %q, %v, want %d and the apply's", version, token, err, readVersion+1)
			}
			if want := slices.Concat([]string{"begin"}, c.move, []string{"commit", apply}); !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			if want := []relocation{{c.item.ID, readVersion, destinationID, c.itemName}}; !slices.Equal(f.records.moved, want) {
				t.Errorf("moved %+v, want %+v", f.records.moved, want)
			}
			change := leaving(c.item, c.leftBehind)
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
			if e.Type != c.event || e.Subject != c.item.ID || !reflect.DeepEqual(recorded, change) {
				t.Errorf("event %s about %s holds %+v, want %s about %s holding %+v", e.Type, e.Subject, recorded, c.event, c.item.ID, change)
			}
		})
	}
}

func TestARestrictedDirectorysMoveNamesBothOldLinks(t *testing.T) {
	f := newFixture(t)
	f.records.restricted = true
	if _, _, err := f.service.Move(t.Context(), child, readVersion, destinationID, readVersion); err != nil {
		t.Fatal(err)
	}
	if want := []accesspg.Change{leaving(child, []string{"parent", "access_parent"})}; !reflect.DeepEqual(f.applier.changes, want) {
		t.Errorf("applied %+v, want %+v", f.applier.changes, want)
	}
}

func TestARenameOrMoveThatDoesNotCommitIsNotApplied(t *testing.T) {
	for _, c := range relocated {
		for _, op := range []struct {
			name  string
			steps []string
			run   func(*changes.Service) error
		}{
			{"rename", c.rename, func(s *changes.Service) error {
				_, err := s.Rename(t.Context(), c.item, readVersion, "renamed")
				return err
			}},
			{"move", c.move, func(s *changes.Service) error {
				_, _, err := s.Move(t.Context(), c.item, readVersion, destinationID, readVersion)
				return err
			}},
		} {
			for i, failing := range append(slices.Clone(op.steps), "commit") {
				t.Run(op.name+" "+c.name+" fails to "+failing, func(t *testing.T) {
					f := newFixture(t)
					f.failing = failing
					want := slices.Concat([]string{"begin"}, op.steps[:min(i+1, len(op.steps))], []string{"rollback"})
					if failing == "commit" {
						f.log.FailCommit = errors.New("commit failed")
						want[len(want)-1] = "commit"
					}
					err := op.run(f.service)
					if err == nil || errors.Is(err, changes.ErrNotApplied) {
						t.Errorf("%v, want an error other than ErrNotApplied", err)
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
}

func TestARefusedRenameOrMoveMovesNothing(t *testing.T) {
	root := access.Resource{Type: "directory", ID: blobfs.RootID}
	missing := access.Resource{Type: "directory", ID: destinationID}
	for _, c := range []struct {
		name          string
		item          access.Resource
		version       int64
		into          string
		parentVersion int64
		want          error
		renames       bool
	}{
		{"the root", root, readVersion, destinationID, readVersion, changes.ErrRoot, false},
		{"the root at another version", root, readVersion - 1, destinationID, readVersion, changes.ErrRoot, false},
		{"a missing directory", missing, readVersion, parentID, readVersion, blobfs.ErrNotFound, false},
		{"a missing file", access.Resource{Type: "file", ID: childID}, readVersion, destinationID, readVersion, blobfs.ErrNotFound, false},
		{"a directory at another version", child, readVersion - 1, destinationID, readVersion, tree.ErrVersionMismatch, false},
		{"a file at another version", access.Resource{Type: "file", ID: fileID}, readVersion + 1, destinationID, readVersion, tree.ErrVersionMismatch, false},
		{"a stale directory to where it is", child, readVersion - 1, parentID, readVersion, tree.ErrVersionMismatch, false},
		{"a directory to where it is", child, readVersion, parentID, readVersion, changes.ErrAlreadyThere, true},
		{"a file to where it is", access.Resource{Type: "file", ID: fileID}, readVersion, parentID, readVersion, changes.ErrAlreadyThere, true},
		{"a directory into a stale one", child, readVersion, destinationID, readVersion - 1, tree.ErrStale, true},
		{"a file into a stale directory", access.Resource{Type: "file", ID: fileID}, readVersion, destinationID, readVersion - 1, tree.ErrStale, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if _, _, err := f.service.Move(t.Context(), c.item, c.version, c.into, c.parentVersion); !errors.Is(err, c.want) {
				t.Errorf("move: error %v, want %v", err, c.want)
			}
			if len(f.records.moved) != 0 || len(f.sink.events) != 0 || slices.Contains(f.steps(), "commit") {
				t.Errorf("the refused move did %q", f.steps())
			}
			if c.renames {
				return
			}
			if _, err := f.service.Rename(t.Context(), c.item, c.version, "renamed"); !errors.Is(err, c.want) {
				t.Errorf("rename: error %v, want %v", err, c.want)
			}
			if len(f.records.moved) != 0 || slices.Contains(f.steps(), "commit") {
				t.Errorf("the refused rename did %q", f.steps())
			}
		})
	}
}

func TestAMoveNotYetAppliedSaysSo(t *testing.T) {
	for _, c := range relocated {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.applier.err = errApply
			if _, _, err := f.service.Move(t.Context(), c.item, readVersion, destinationID, readVersion); !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, errApply) {
				t.Errorf("error %v, want ErrNotApplied wrapping %v", err, errApply)
			}
		})
	}
}

func TestTheLevelLimitCountsWhatAMovedDirectoryHolds(t *testing.T) {
	for _, c := range []struct {
		name                 string
		limit, level, height int
		refused              bool
	}{
		{"the default, at its edge", 0, 30, 2, false},
		{"the default, past it by what it holds", 0, 30, 3, true},
		{"the default, past it by itself", 0, 33, 0, true},
		{"a lower limit, at its edge", 3, 1, 2, false},
		{"a lower limit, past it", 3, 2, 2, true},
		{"a lower limit, with more beneath than it counts", 3, 1, 9, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.records.level, f.records.height = c.level, c.height
			service := changes.New(f.db, f.records, newRecorder(f.sink), f.applier, changes.Options{LevelLimit: c.limit})
			_, _, err := service.Move(t.Context(), child, readVersion, destinationID, readVersion)
			if c.refused != errors.Is(err, changes.ErrTooDeep) || !c.refused && err != nil {
				t.Errorf("level %d holding %d more: %v, want it refused as ErrTooDeep: %v", c.level, c.height, err, c.refused)
			}
			if c.refused && (len(f.sink.events) != 0 || slices.Contains(f.steps(), "commit")) {
				t.Errorf("a refused move left %d events after %q", len(f.sink.events), f.steps())
			}
			if _, _, err := service.Move(t.Context(), access.Resource{Type: "file", ID: fileID}, readVersion, destinationID, readVersion); err != nil {
				t.Errorf("a file: %v", err)
			}
			if _, err := service.Rename(t.Context(), child, readVersion, "renamed"); err != nil {
				t.Errorf("a rename: %v", err)
			}
		})
	}
}

func TestARenameOrMoveOfAnotherTypeIsRefused(t *testing.T) {
	f := newFixture(t)
	group := access.Resource{Type: "group", ID: childID}
	if _, err := f.service.Rename(t.Context(), group, readVersion, "renamed"); err == nil {
		t.Error("a group was renamed")
	}
	if _, _, err := f.service.Move(t.Context(), group, readVersion, destinationID, readVersion); err == nil {
		t.Error("a group was moved")
	}
}
