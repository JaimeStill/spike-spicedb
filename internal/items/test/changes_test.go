package items_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type store struct {
	root      bool
	holdErr   error
	commitErr error
	applyErr  error
	gone      bool
	level     int
	height    int
	createErr error
	moveErr   error
	ownerErr  error
	groupErr  error
	nestErr   error
	deleteErr error
	clearErr  error
	purgeErr  error
	done      []string
}

func (s *store) changes(db *sqlate.DB) *changes.Service {
	return changes.New(changes.Dependencies{
		DB: db, Tree: s, Groups: groupStore{s}, Grants: s, Recorder: event.NewRecorder(s, "test", event.Options{}), Applier: s,
	}, changes.Options{})
}

const (
	wake       = "wake the sweeper"
	wakeGroups = "wake the groups' sweeper"
)

type groupSweeper struct{ *store }

func (g groupSweeper) Nudge() {
	g.done = append(g.done, wakeGroups)
}

type groupStore struct{ *store }

func (g groupStore) Delete(_ context.Context, _ sqlate.Session, id string) error {
	g.step("delete group", id)
	return g.groupErr
}

func (g groupStore) Create(_ context.Context, _ sqlate.Session, name string) (groups.Group, error) {
	g.step("create group", name)
	return groups.Group{ID: groupID, Name: name}, g.groupErr
}

func (g groupStore) Rename(_ context.Context, _ sqlate.Session, id, name string) error {
	g.step("rename group to "+name, id)
	return g.groupErr
}

func (g groupStore) Find(_ context.Context, _ sqlate.Session, id string) (groups.Group, error) {
	return groups.Group{ID: id}, g.groupErr
}

func (g groupStore) Hold(_ context.Context, _ sqlate.Session, id string) error {
	g.step("hold group", id)
	return g.groupErr
}

func (g groupStore) LockNesting(context.Context, *sqlate.Tx) error { return nil }

func (g groupStore) Nest(_ context.Context, _ sqlate.Session, groupID, memberID string) error {
	g.step("nest "+memberID+" in", groupID)
	return g.nestErr
}

func (g groupStore) Unnest(_ context.Context, _ sqlate.Session, groupID, memberID string) error {
	g.step("take "+memberID+" out of", groupID)
	return nil
}

func (g groupStore) Nested(context.Context, sqlate.Session, string, string) (bool, error) {
	return false, nil
}

func (s *store) step(name, id string) {
	s.done = append(s.done, name+" "+id)
}

func (s *store) Hold(_ context.Context, _ sqlate.Session, id string, version int64) error {
	s.step(fmt.Sprintf("hold at %d", version), id)
	return s.holdErr
}

func (s *store) HoldAtAnyVersion(_ context.Context, _ sqlate.Session, id string) error {
	s.step("hold", id)
	return nil
}

func (s *store) HoldFile(ctx context.Context, session sqlate.Session, id string, version int64) error {
	return s.Hold(ctx, session, id, version)
}

func (s *store) LockOwners(context.Context, *sqlate.Tx) error { return nil }

func (s *store) KeepOwner(context.Context, sqlate.Session, sharing.Entry) error { return s.ownerErr }

func (s *store) Record(_ context.Context, _ sqlate.Session, e sharing.Entry) error {
	s.step(fmt.Sprintf("log that %s made %s:%s#%s %q on", e.By, e.Holder.Type, e.Holder.ID, e.Holder.Relation, e.Role), e.On.ID)
	return nil
}

func (s *store) Required(context.Context, sqlate.Session, access.Resource, access.Subject) ([]access.Update, error) {
	return nil, nil
}

func (s *store) Placement(_ context.Context, _ sqlate.Session, id string) (tree.Placement, error) {
	if s.root {
		return tree.Placement{ID: id, Version: directoryVersion}, nil
	}
	parent := parentID
	return tree.Placement{ID: id, ParentID: &parent, Name: "payroll", Version: directoryVersion}, nil
}

func (s *store) FilePlacement(_ context.Context, _ sqlate.Session, id string) (tree.Placement, error) {
	parent := directoryID
	return tree.Placement{ID: id, ParentID: &parent, Name: "salaries.md", Version: fileVersion}, nil
}

func (s *store) LockTree(context.Context, *sqlate.Tx) error { return nil }

func (s *store) Level(context.Context, sqlate.Session, string) (int, error) { return s.level, nil }

func (s *store) Height(_ context.Context, _ sqlate.Session, _ string, most int) (int, error) {
	return min(s.height, most), nil
}

func (s *store) relocate(from tree.Placement, parentID, name string) error {
	if s.moveErr != nil {
		return s.moveErr
	}
	s.step(fmt.Sprintf("place %s at %d as %s in", from.ID, from.Version, name), parentID)
	return nil
}

func (s *store) MoveDirectory(_ context.Context, _ *sqlate.Tx, from tree.Placement, parentID, name string) (blobfs.Directory, error) {
	return blobfs.Directory{Version: from.Version + 1}, s.relocate(from, parentID, name)
}

func (s *store) MoveFile(_ context.Context, _ sqlate.Session, from tree.Placement, directoryID, name string) (blobfs.File, error) {
	return blobfs.File{Version: from.Version + 1}, s.relocate(from, directoryID, name)
}

func (s *store) CreateDirectory(_ context.Context, _ sqlate.Session, parentID, name string) (blobfs.Directory, error) {
	if s.createErr != nil {
		return blobfs.Directory{}, s.createErr
	}
	s.step("create "+name+" in", parentID)
	return blobfs.Directory{ID: childID, ParentID: &parentID, Name: name, Version: 1}, nil
}

func (s *store) CreateFile(_ context.Context, _ sqlate.Session, parentID, name, contentType string) (blobfs.File, error) {
	if s.createErr != nil {
		return blobfs.File{}, s.createErr
	}
	s.step("create "+name+" as "+contentType+" in", parentID)
	return blobfs.File{ID: fileID, DirectoryID: parentID, Name: name, ContentType: contentType, Version: 2, Size: new(int64)}, nil
}

func (s *store) Restrict(_ context.Context, _ sqlate.Session, id string) error {
	s.step("restrict", id)
	return nil
}

func (s *store) Unrestrict(_ context.Context, _ sqlate.Session, id string) error {
	s.step("unrestrict", id)
	return nil
}

func (s *store) DeleteFile(_ context.Context, _ *sqlate.Tx, id string, version int64) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.step(fmt.Sprintf("delete at %d", version), id)
	return nil
}

func (s *store) DeleteDirectory(ctx context.Context, tx *sqlate.Tx, id string, version int64) error {
	if s.root {
		return blobfs.ErrRootDirectory
	}
	return s.DeleteFile(ctx, tx, id, version)
}

func (s *store) Nudge() { s.done = append(s.done, wake) }

func (s *store) PurgeFile(_ context.Context, _ sqlate.Session, id string) error {
	s.step("purge", id)
	return s.purgeErr
}

func (s *store) Clear(_ context.Context, item access.Resource) (string, error) {
	s.step("clear "+item.Type, item.ID)
	return "cleared", s.clearErr
}

func (s *store) Write(_ context.Context, _ *sqlate.Tx, events ...event.Event) error {
	for _, e := range events {
		s.step("record", e.Subject)
	}
	return nil
}

func (s *store) Apply(_ context.Context, change accesspg.Change) (string, error) {
	s.step("apply", change.Item.ID)
	if s.gone {
		return "", nil
	}
	return "written", s.applyErr
}

func (s *store) expect(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(s.done, want) {
		t.Errorf("the change did\n%q\nwant\n%q", s.done, want)
	}
}

var (
	operations = []string{"restrict", "unrestrict"}
	managed    = map[string]bool{"restrict": true, "unrestrict": true, "manage": true}
)

func post(t *testing.T, e *engine, st *store, operation string) *httptest.ResponseRecorder {
	t.Helper()
	w, _ := send(t, e, st, http.MethodPost, "/api/directories/"+directoryID+"/"+operation, directoryRow(false))
	return w
}

func held() string { return "hold at 3 " + directoryID }

func TestAChangeChecksItsOwnPermissionThenRunsAtTheVersionRead(t *testing.T) {
	for _, operation := range operations {
		t.Run(operation, func(t *testing.T) {
			e, st := &engine{allowed: map[string]bool{operation: true}}, &store{}
			w := post(t, e, st, operation)
			if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
				t.Errorf("status %d with %q, want 204 with nothing", w.Code, w.Body)
			}
			expectReads(t, e, asked(access.Consistent(), operation, "directory:"+directoryID))
			st.expect(t, held(), operation+" "+directoryID, "record "+directoryID, "apply "+directoryID)
		})
	}
}

func TestARefusedChangeChangesNothing(t *testing.T) {
	for _, operation := range operations {
		on := "directory:" + directoryID
		own := asked(access.Consistent(), operation, on)
		opens, manages := asked(access.Consistent(), "open", on), asked(access.Consistent(), "manage", on)
		for _, c := range []struct {
			name    string
			allowed map[string]bool
			status  int
			reads   []read
		}{
			{"a caller who may open it", opened, http.StatusForbidden, []read{own, opens}},
			{"a caller who may manage it", map[string]bool{"manage": true}, http.StatusForbidden, []read{own, opens, manages}},
			{"a caller who sees nothing", nil, http.StatusNotFound, []read{own, opens, manages}},
		} {
			t.Run(operation+", "+c.name, func(t *testing.T) {
				e, st := &engine{allowed: c.allowed}, &store{}
				expectProblem(t, post(t, e, st, operation), c.status)
				expectReads(t, e, c.reads...)
				st.expect(t)
			})
		}
	}
}

func TestAChangeThatCannotBeCheckedChangesNothing(t *testing.T) {
	for _, operation := range operations {
		target := "/api/directories/" + directoryID + "/" + operation
		t.Run(operation+" a missing directory", func(t *testing.T) {
			e, st := &engine{allowed: managed}, &store{}
			w, _ := send(t, e, st, http.MethodPost, target, noRow(directoryRow(false)))
			expectProblem(t, w, http.StatusNotFound)
			expectReads(t, e)
			st.expect(t)
		})
		t.Run(operation+" a malformed id", func(t *testing.T) {
			e, st := &engine{allowed: managed}, &store{}
			w, _ := send(t, e, st, http.MethodPost, "/api/directories/payroll/"+operation)
			expectProblem(t, w, http.StatusBadRequest)
			expectReads(t, e)
			st.expect(t)
		})
		for _, at := range []string{operation, "open", "manage"} {
			t.Run(operation+" with no answer for "+at, func(t *testing.T) {
				st := &store{}
				w := post(t, &engine{err: errors.New("SpiceDB is unreachable"), failAt: at}, st, operation)
				expectProblem(t, w, http.StatusServiceUnavailable)
				if strings.Contains(w.Body.String(), items.NotAppliedType) {
					t.Errorf("nothing was recorded, and the body says it was: %s", w.Body)
				}
				st.expect(t)
			})
		}
	}
}

func TestAChangeThatStopsPartwaySaysWhatWasRecorded(t *testing.T) {
	for _, operation := range operations {
		for _, c := range []struct {
			name   string
			store  store
			status int
		}{
			{"on the root", store{root: true}, http.StatusBadRequest},
			{"on a directory that changed since its check", store{holdErr: fmt.Errorf("hold: %w", tree.ErrStale)}, http.StatusConflict},
			{"on a directory deleted since its check", store{holdErr: fmt.Errorf("hold: %w", blobfs.ErrNotFound)}, http.StatusNotFound},
			{"out of time before its commit", store{holdErr: fmt.Errorf("hold: %w", context.DeadlineExceeded)}, http.StatusServiceUnavailable},
		} {
			t.Run(operation+" "+c.name, func(t *testing.T) {
				w := post(t, &engine{allowed: managed}, &c.store, operation)
				expectProblem(t, w, c.status)
				if strings.Contains(w.Body.String(), items.NotAppliedType) {
					t.Errorf("nothing was recorded, and the body says it was: %s", w.Body)
				}
				c.store.expect(t, held())
			})
		}
		t.Run(operation+" on a directory deleted before its apply", func(t *testing.T) {
			expectProblem(t, post(t, &engine{allowed: managed}, &store{gone: true}, operation), http.StatusNotFound)
		})
		t.Run(operation+" recorded and not applied", func(t *testing.T) {
			cause := fmt.Errorf("write: %w", context.DeadlineExceeded)
			w := post(t, &engine{allowed: managed}, &store{applyErr: cause}, operation)
			expectProblem(t, w, http.StatusServiceUnavailable)
			var p web.Problem
			if err := p.UnmarshalJSON(w.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if p.Type != items.NotAppliedType || p.Extras["id"] != directoryID || !strings.Contains(p.Detail, "is recorded and will be applied") {
				t.Errorf("the problem is %+v, want %s about %s", p, items.NotAppliedType, directoryID)
			}
			if strings.Contains(w.Body.String(), cause.Error()) {
				t.Errorf("the body carries the cause: %s", w.Body)
			}
		})
	}
}

func TestAFailedCommitSaysTheChangeMayBeRecorded(t *testing.T) {
	for _, operation := range operations {
		t.Run(operation, func(t *testing.T) {
			w := post(t, &engine{allowed: managed}, &store{commitErr: sqlate.ErrConnectionFailed}, operation)
			expectProblem(t, w, http.StatusInternalServerError)
			if !strings.Contains(w.Body.String(), "may be recorded") {
				t.Errorf("the body doesn't say the change may be recorded: %s", w.Body)
			}
		})
	}
}
