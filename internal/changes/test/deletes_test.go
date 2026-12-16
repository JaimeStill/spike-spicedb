package changes_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

func TestADeleteCommitsThenClearsTheFileThenRemovesItsRow(t *testing.T) {
	f := newFixture(t)
	if err := f.service.DeleteFile(t.Context(), fileID, readVersion); err != nil {
		t.Fatal(err)
	}
	if want := []string{"begin", deleteFile, "commit", clearItem, purgeFile}; !slices.Equal(f.steps(), want) {
		t.Errorf("steps %q, want %q", f.steps(), want)
	}
	if want := []access.Resource{{Type: "file", ID: fileID}}; !slices.Equal(f.applier.cleared, want) {
		t.Errorf("cleared %v, want %v", f.applier.cleared, want)
	}
	if len(f.sink.events) != 0 || len(f.applier.changes) != 0 {
		t.Errorf("the delete recorded %v and applied %v, want neither", f.sink.events, f.applier.changes)
	}
}

func TestADirectorysDeleteCommitsAndLeavesTheRestToTheSweeper(t *testing.T) {
	f := newFixture(t)
	if err := f.service.DeleteDirectory(t.Context(), childID, readVersion); err != nil {
		t.Fatal(err)
	}
	if want := []string{"begin", deleteDirectory, "commit"}; !slices.Equal(f.steps(), want) {
		t.Errorf("steps %q, want %q", f.steps(), want)
	}
}

func TestADeleteThatDoesNotCommitClearsNothing(t *testing.T) {
	ofFile, ofDirectory := (*changes.Service).DeleteFile, (*changes.Service).DeleteDirectory
	for _, c := range []struct {
		name      string
		run       func(*changes.Service, context.Context, string, int64) error
		id        string
		version   int64
		failing   string
		steps     []string
		want      error
		uncertain bool
	}{
		{"a missing file", ofFile, childID, readVersion, "", []string{"begin", "rollback"}, blobfs.ErrNotFound, false},
		{"a file at another version", ofFile, fileID, readVersion - 1, "", []string{"begin", "rollback"}, tree.ErrVersionMismatch, false},
		{"a file's failed delete", ofFile, fileID, readVersion, deleteFile, []string{"begin", deleteFile, "rollback"}, nil, false},
		{"a file's failed commit", ofFile, fileID, readVersion, "commit", []string{"begin", deleteFile, "commit"}, nil, true},
		{"the root", ofDirectory, blobfs.RootID, readVersion, "", []string{"begin", "rollback"}, changes.ErrRoot, false},
		{"a missing directory", ofDirectory, fileID, readVersion, "", []string{"begin", "rollback"}, blobfs.ErrNotFound, false},
		{"a directory at another version", ofDirectory, childID, readVersion - 1, "", []string{"begin", "rollback"}, tree.ErrVersionMismatch, false},
		{"a directory's failed delete", ofDirectory, childID, readVersion, deleteDirectory, []string{"begin", deleteDirectory, "rollback"}, nil, false},
		{"a directory's failed commit", ofDirectory, childID, readVersion, "commit", []string{"begin", deleteDirectory, "commit"}, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.failing = c.failing
			if c.failing == "commit" {
				f.log.FailCommit = errors.New("commit failed")
			}
			err := c.run(f.service, t.Context(), c.id, c.version)
			if err == nil || c.want != nil && !errors.Is(err, c.want) || errors.Is(err, changes.ErrNotCleared) {
				t.Errorf("error %v, want %v, and never ErrNotCleared", err, c.want)
			}
			if errors.Is(err, changes.ErrUncertain) != c.uncertain {
				t.Errorf("%v matches ErrUncertain: %v, want %v", err, !c.uncertain, c.uncertain)
			}
			if !slices.Equal(f.steps(), c.steps) {
				t.Errorf("steps %q, want %q", f.steps(), c.steps)
			}
		})
	}
}

func TestADeleteWhoseCleanupFailsSaysTheFileIsDeleted(t *testing.T) {
	for failing, steps := range map[string][]string{
		clearItem: {"begin", deleteFile, "commit", clearItem},
		purgeFile: {"begin", deleteFile, "commit", clearItem, purgeFile},
	} {
		t.Run(failing, func(t *testing.T) {
			f := newFixture(t)
			f.failing = failing
			if err := f.service.DeleteFile(t.Context(), fileID, readVersion); !errors.Is(err, changes.ErrNotCleared) || errors.Is(err, changes.ErrUncertain) {
				t.Errorf("error %v, want ErrNotCleared alone", err)
			}
			if !slices.Equal(f.steps(), steps) {
				t.Errorf("steps %q, want %q", f.steps(), steps)
			}
		})
	}
	f := newFixture(t)
	f.applier.err = errApply
	if err := f.service.DeleteFile(t.Context(), fileID, readVersion); !errors.Is(err, changes.ErrNotCleared) || !errors.Is(err, errApply) {
		t.Errorf("error %v, want ErrNotCleared wrapping %v", err, errApply)
	}
}

func TestStateRequiresNothingOfAnItemBeingDeleted(t *testing.T) {
	required := []access.Update{{Operation: access.Touch, Relationship: access.Relationship{Relation: "viewer", Subject: sharing.User("paula")}}}
	for _, item := range []access.Resource{child, {Type: "file", ID: fileID}} {
		for name, holder := range map[string]access.Subject{"its links": {}, "a grant": sharing.User("paula")} {
			t.Run(item.Type+", "+name, func(t *testing.T) {
				for _, deleting := range []bool{false, true} {
					state := changes.State(&records{deleting: deleting}, &known{}, &grants{required: required})
					got, err := state(t.Context(), nil, item, holder)
					if err != nil {
						t.Fatal(err)
					}
					if (len(got) == 0) != deleting {
						t.Errorf("with the item being deleted %v, the state requires %+v", deleting, got)
					}
				}
			})
		}
	}
	if got, err := changes.State(&records{restricted: true, deleting: true}, &known{}, &grants{})(t.Context(), nil, child, access.Subject{}); err != nil || !reflect.DeepEqual(got, []access.Update(nil)) {
		t.Errorf("a restricted directory being deleted: %+v, %v, want nothing", got, err)
	}
}
