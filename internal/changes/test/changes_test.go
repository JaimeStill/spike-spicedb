package changes_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	parentID     = "01a275db-9cde-7661-b15d-b6ccfb021ce9"
	childID      = "01a275db-9cfb-7288-862b-2ce676c4a720"
	childIDUpper = "01A275DB-9CFB-7288-862B-2CE676C4A720"

	readVersion = int64(3)

	fileID = "01a275db-9d15-7737-aab5-8b148338e9ff"

	lockTree          = "lock the tree"
	holdDirectory     = "hold the directory"
	holdFile          = "hold the file"
	holdParent        = "hold the item's directory at any version"
	readLevel         = "read the level"
	readHeight        = "read the height"
	moveDirectory     = "move the directory"
	moveFile          = "move the file"
	createDirectory   = "create the directory"
	createFile        = "create the file"
	recordRestriction = "record the restriction"
	removeRestriction = "remove the restriction"
	deleteFile        = "delete the file"
	deleteDirectory   = "delete the directory"
	purgeFile         = "purge the file"
	recordEvent       = "record the event"
	apply             = "apply"
	clearItem         = "clear"
)

var (
	child    = access.Resource{Type: "directory", ID: childID}
	errApply = errors.New("the engine is unreachable")
)

func link(relation string) access.Relationship {
	return access.Relationship{
		Resource: child,
		Relation: relation,
		Subject:  access.Subject{Type: "directory", ID: parentID},
	}
}

type journal struct {
	t       *testing.T
	db      *sqlate.DB
	log     *sqltest.Recorder
	failing string
}

func (j *journal) step(ctx context.Context, session sqlate.Session, name string) error {
	response := sqltest.Response{}
	if name == j.failing {
		response.Err = errors.New(name + " failed")
	}
	j.log.Queue(response)
	_, err := session.ExecContext(ctx, name)
	return err
}

func (j *journal) inTransaction(session sqlate.Session, name string) {
	j.t.Helper()
	if _, ok := session.(*sqlate.Tx); !ok {
		j.t.Errorf("%s ran on a %T, want the change's transaction", name, session)
	}
}

func (j *journal) steps() []string {
	var steps []string
	for _, c := range j.log.Calls() {
		if c.SQL != "" {
			steps = append(steps, c.SQL)
		} else {
			steps = append(steps, string(c.Op))
		}
	}
	return steps
}

type records struct {
	*journal
	restricted bool
	deleting   bool
	level      int
	height     int
	err        error
	moved      []relocation
}

func (r *records) Placement(_ context.Context, _ sqlate.Session, id string) (tree.Placement, error) {
	if r.err != nil {
		return tree.Placement{}, r.err
	}
	switch id {
	case blobfs.RootID:
		return tree.Placement{ID: id}, nil
	case childID, childIDUpper:
		parent := parentID
		return tree.Placement{ID: childID, ParentID: &parent, Name: "audits", Version: readVersion, Restricted: r.restricted, Deleting: r.deleting}, nil
	}
	return tree.Placement{}, blobfs.ErrNotFound
}

func (r *records) FilePlacement(_ context.Context, _ sqlate.Session, id string) (tree.Placement, error) {
	if r.err != nil {
		return tree.Placement{}, r.err
	}
	if id != fileID {
		return tree.Placement{}, blobfs.ErrNotFound
	}
	parent := parentID
	return tree.Placement{ID: fileID, ParentID: &parent, Name: "plan.md", Version: readVersion, Deleting: r.deleting}, nil
}

func (r *records) LockTree(ctx context.Context, tx *sqlate.Tx) error {
	return r.step(ctx, tx, lockTree)
}

func (r *records) Level(ctx context.Context, session sqlate.Session, _ string) (int, error) {
	r.inTransaction(session, readLevel)
	return r.level, r.step(ctx, session, readLevel)
}

func (r *records) Height(ctx context.Context, session sqlate.Session, _ string, most int) (int, error) {
	r.inTransaction(session, readHeight)
	return min(r.height, most), r.step(ctx, session, readHeight)
}

type relocation struct {
	id           string
	version      int64
	parent, name string
}

func (r *records) relocate(ctx context.Context, session sqlate.Session, step string, to relocation) error {
	r.inTransaction(session, step)
	r.moved = append(r.moved, to)
	return r.step(ctx, session, step)
}

func (r *records) MoveDirectory(ctx context.Context, tx *sqlate.Tx, from tree.Placement, parentID, name string) (blobfs.Directory, error) {
	return blobfs.Directory{Version: from.Version + 1}, r.relocate(ctx, tx, moveDirectory, relocation{from.ID, from.Version, parentID, name})
}

func (r *records) MoveFile(ctx context.Context, session sqlate.Session, from tree.Placement, directoryID, name string) (blobfs.File, error) {
	return blobfs.File{Version: from.Version + 1}, r.relocate(ctx, session, moveFile, relocation{from.ID, from.Version, directoryID, name})
}

func (r *records) CreateDirectory(ctx context.Context, session sqlate.Session, parentID, name string) (blobfs.Directory, error) {
	r.inTransaction(session, createDirectory)
	if err := r.step(ctx, session, createDirectory); err != nil {
		return blobfs.Directory{}, err
	}
	return blobfs.Directory{ID: childID, ParentID: &parentID, Name: name}, nil
}

func (r *records) CreateFile(ctx context.Context, session sqlate.Session, directoryID, name, contentType string) (blobfs.File, error) {
	r.inTransaction(session, createFile)
	if err := r.step(ctx, session, createFile); err != nil {
		return blobfs.File{}, err
	}
	return blobfs.File{ID: fileID, DirectoryID: directoryID, Name: name, ContentType: contentType}, nil
}

func (r *records) Hold(ctx context.Context, session sqlate.Session, _ string, version int64) error {
	r.inTransaction(session, holdDirectory)
	if version != readVersion {
		return tree.ErrStale
	}
	return r.step(ctx, session, holdDirectory)
}

func (r *records) HoldAtAnyVersion(ctx context.Context, session sqlate.Session, id string) error {
	r.inTransaction(session, holdParent)
	if id != parentID {
		r.t.Errorf("held %s, want the item's directory, %s", id, parentID)
	}
	return r.step(ctx, session, holdParent)
}

func (r *records) HoldFile(ctx context.Context, session sqlate.Session, _ string, version int64) error {
	r.inTransaction(session, holdFile)
	if version != readVersion {
		return tree.ErrStale
	}
	return r.step(ctx, session, holdFile)
}

func (r *records) DeleteFile(ctx context.Context, tx *sqlate.Tx, id string, version int64) error {
	if id != fileID {
		return blobfs.ErrNotFound
	}
	if version != readVersion {
		return tree.ErrVersionMismatch
	}
	return r.step(ctx, tx, deleteFile)
}

func (r *records) DeleteDirectory(ctx context.Context, tx *sqlate.Tx, id string, version int64) error {
	switch {
	case id == blobfs.RootID:
		return blobfs.ErrRootDirectory
	case id != childID:
		return blobfs.ErrNotFound
	case version != readVersion:
		return tree.ErrVersionMismatch
	}
	return r.step(ctx, tx, deleteDirectory)
}

func (r *records) PurgeFile(ctx context.Context, session sqlate.Session, id string) error {
	if _, ok := session.(*sqlate.Tx); ok || id != fileID {
		r.t.Errorf("%s was purged on a %T, want %s, outside any transaction", id, session, fileID)
	}
	return r.step(ctx, session, purgeFile)
}

func (r *records) Restrict(ctx context.Context, session sqlate.Session, _ string) error {
	r.inTransaction(session, recordRestriction)
	return r.step(ctx, session, recordRestriction)
}

func (r *records) Unrestrict(ctx context.Context, session sqlate.Session, _ string) error {
	r.inTransaction(session, removeRestriction)
	return r.step(ctx, session, removeRestriction)
}

type sink struct {
	*journal
	events []event.Event
}

func (s *sink) Write(ctx context.Context, tx *sqlate.Tx, events ...event.Event) error {
	s.events = append(s.events, events...)
	return s.step(ctx, tx, recordEvent)
}

type applier struct {
	*journal
	token   string
	err     error
	changes []accesspg.Change
	cleared []access.Resource
}

func (a *applier) Apply(ctx context.Context, change accesspg.Change) (string, error) {
	a.changes = append(a.changes, change)
	if err := a.step(ctx, a.db, apply); err != nil {
		return "", err
	}
	return a.token, a.err
}

func (a *applier) Clear(ctx context.Context, item access.Resource) (string, error) {
	a.cleared = append(a.cleared, item)
	if err := a.step(ctx, a.db, clearItem); err != nil {
		return "", err
	}
	return a.token, a.err
}

type fixture struct {
	*journal
	records *records
	known   *known
	grants  *grants
	sink    *sink
	applier *applier
	service *changes.Service
}

func newFixture(t *testing.T) *fixture {
	pool, log := sqltest.Open(t)
	j := &journal{t: t, db: sqlate.Wrap(pool, sqltest.Dialect{}), log: log}
	f := &fixture{journal: j, records: &records{journal: j}, sink: &sink{journal: j}, applier: &applier{journal: j, token: "written"}}
	f.known, f.grants = &known{journal: j}, &grants{journal: j}
	f.service = changes.New(f.over(f.records), changes.Options{})
	return f
}

func (f *fixture) over(tree changes.Tree) changes.Dependencies {
	return changes.Dependencies{DB: f.db, Tree: tree, Groups: f.known, Grants: f.grants, Recorder: newRecorder(f.sink), Applier: f.applier}
}

func newRecorder(s event.Sink[*sqlate.Tx]) *event.Recorder[*sqlate.Tx] {
	return event.NewRecorder(s, "test", event.Options{})
}

var operations = []struct {
	name string
	run  func(*changes.Service, context.Context, string, int64) (string, error)
	step string
	want accesspg.Change
}{
	{"restrict", (*changes.Service).Restrict, recordRestriction,
		accesspg.Change{Item: child, Left: []access.Relationship{link("access_parent")}}},
	{"unrestrict", (*changes.Service).Unrestrict, removeRestriction, accesspg.Change{Item: child}},
}

func TestAChangeCommitsWithItsEventThenIsApplied(t *testing.T) {
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			f := newFixture(t)
			token, err := op.run(f.service, t.Context(), childID, readVersion)
			if err != nil || token != "written" {
				t.Fatalf("%q, %v, want the apply's token", token, err)
			}
			if want := []string{"begin", holdDirectory, op.step, recordEvent, "commit", apply}; !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			if want := []accesspg.Change{op.want}; !reflect.DeepEqual(f.applier.changes, want) {
				t.Errorf("applied %+v, want %+v", f.applier.changes, want)
			}
			if len(f.sink.events) != 1 {
				t.Fatalf("%d events, want 1", len(f.sink.events))
			}
			e := f.sink.events[0]
			if e.Type != "spike.directory.changed" || e.Subject != childID {
				t.Errorf("event %s about %s, want spike.directory.changed about %s", e.Type, e.Subject, childID)
			}
			var recorded accesspg.Change
			if err := json.Unmarshal(e.Data, &recorded); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(recorded, op.want) {
				t.Errorf("the event holds %+v, want %+v", recorded, op.want)
			}
		})
	}
}

func TestAChangeNamesTheDirectoryAsPostgreSQLWritesItsID(t *testing.T) {
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			f := newFixture(t)
			if _, err := op.run(f.service, t.Context(), childIDUpper, readVersion); err != nil {
				t.Fatal(err)
			}
			if want := []accesspg.Change{op.want}; !reflect.DeepEqual(f.applier.changes, want) {
				t.Errorf("applied %+v, want %+v", f.applier.changes, want)
			}
		})
	}
}

func TestAChangeThatDoesNotCommitIsNotApplied(t *testing.T) {
	for _, op := range operations {
		for _, c := range []struct {
			failing string
			want    []string
		}{
			{holdDirectory, []string{"begin", holdDirectory, "rollback"}},
			{op.step, []string{"begin", holdDirectory, op.step, "rollback"}},
			{recordEvent, []string{"begin", holdDirectory, op.step, recordEvent, "rollback"}},
			{"commit", []string{"begin", holdDirectory, op.step, recordEvent, "commit"}},
		} {
			t.Run(op.name+" fails to "+c.failing, func(t *testing.T) {
				f := newFixture(t)
				f.failing = c.failing
				if c.failing == "commit" {
					f.log.FailCommit = errors.New("commit failed")
				}
				token, err := op.run(f.service, t.Context(), childID, readVersion)
				if err == nil || errors.Is(err, changes.ErrNotApplied) || token != "" {
					t.Errorf("%q, %v, want no token and an error other than ErrNotApplied", token, err)
				}
				if uncertain := errors.Is(err, changes.ErrUncertain); uncertain != (c.failing == "commit") {
					t.Errorf("%v matches ErrUncertain: %v, want that of a failed commit alone", err, uncertain)
				}
				if !slices.Equal(f.steps(), c.want) {
					t.Errorf("steps %q, want %q", f.steps(), c.want)
				}
			})
		}
	}
}

func TestAFailedApplyIsRecordedNotYetApplied(t *testing.T) {
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			f := newFixture(t)
			f.applier.err = errApply
			token, err := op.run(f.service, t.Context(), childID, readVersion)
			if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, errApply) {
				t.Errorf("error %v, want ErrNotApplied wrapping %v", err, errApply)
			}
			if token != "" {
				t.Errorf("token %q, want none", token)
			}
		})
	}
}

func TestAnApplyWithNothingToWriteIsNotFound(t *testing.T) {
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			f := newFixture(t)
			f.applier.token = ""
			token, err := op.run(f.service, t.Context(), childID, readVersion)
			if !errors.Is(err, blobfs.ErrNotFound) || errors.Is(err, changes.ErrNotApplied) || token != "" {
				t.Errorf("%q, %v, want no token and blobfs.ErrNotFound alone", token, err)
			}
		})
	}
}

func TestARefusedChangeRecordsNothing(t *testing.T) {
	for _, op := range operations {
		for _, c := range []struct {
			name string
			id   string
			want error
		}{
			{"the root", blobfs.RootID, changes.ErrRoot},
			{"a missing directory", parentID, blobfs.ErrNotFound},
		} {
			t.Run(op.name+" "+c.name, func(t *testing.T) {
				f := newFixture(t)
				if _, err := op.run(f.service, t.Context(), c.id, readVersion); !errors.Is(err, c.want) {
					t.Errorf("error %v, want %v", err, c.want)
				}
				if want := []string{"begin", holdDirectory, "rollback"}; !slices.Equal(f.steps(), want) {
					t.Errorf("steps %q, want %q", f.steps(), want)
				}
			})
		}
	}
}

func TestAChangeToAStaleDirectoryRecordsNothing(t *testing.T) {
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			f := newFixture(t)
			if _, err := op.run(f.service, t.Context(), childID, readVersion-1); !errors.Is(err, tree.ErrStale) {
				t.Errorf("error %v, want tree.ErrStale", err)
			}
			if want := []string{"begin", "rollback"}; !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
		})
	}
}

func TestStateRequiresTheLinksOfTheRecord(t *testing.T) {
	touch := func(relation string) access.Update {
		return access.Update{Operation: access.Touch, Relationship: link(relation)}
	}
	for _, c := range []struct {
		name       string
		id         string
		restricted bool
		want       []access.Update
	}{
		{"an inheriting directory", childID, false, []access.Update{touch("parent"), touch("access_parent")}},
		{"a restricted directory", childID, true, []access.Update{touch("parent"),
			{Operation: access.Delete, Relationship: link("access_parent")}}},
		{"the root", blobfs.RootID, false, nil},
		{"a missing directory", parentID, false, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := changes.State(&records{restricted: c.restricted}, &known{}, &grants{})(t.Context(), nil, access.Resource{Type: "directory", ID: c.id}, access.Subject{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("updates %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestStateRequiresAFilesParentAlone(t *testing.T) {
	state := changes.State(&records{}, &known{}, &grants{})
	got, err := state(t.Context(), nil, access.Resource{Type: "file", ID: fileID}, access.Subject{})
	if err != nil {
		t.Fatal(err)
	}
	want := []access.Update{{Operation: access.Touch, Relationship: access.Relationship{
		Resource: access.Resource{Type: "file", ID: fileID},
		Relation: "parent",
		Subject:  access.Subject{Type: "directory", ID: parentID},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("updates %+v, want %+v", got, want)
	}
	if got, err := state(t.Context(), nil, access.Resource{Type: "file", ID: childID}, access.Subject{}); err != nil || got != nil {
		t.Errorf("a missing file: %+v, %v, want nothing", got, err)
	}
}

func TestStateFails(t *testing.T) {
	unreachable := errors.New("the database is unreachable")
	if _, err := changes.State(&records{err: unreachable}, &known{}, &grants{})(t.Context(), nil, child, access.Subject{}); !errors.Is(err, unreachable) {
		t.Errorf("error %v, want %v", err, unreachable)
	}
	if _, err := changes.State(&records{err: unreachable}, &known{}, &grants{})(t.Context(), nil, access.Resource{Type: "file", ID: fileID}, access.Subject{}); !errors.Is(err, unreachable) {
		t.Errorf("a file: error %v, want %v", err, unreachable)
	}
	if updates, err := changes.State(&records{}, &known{}, &grants{})(t.Context(), nil, access.Resource{Type: "user", ID: childID}, access.Subject{}); err == nil {
		t.Errorf("a user's state is %+v, want an error", updates)
	}
}

func TestConstructorsRequireEachDependency(t *testing.T) {
	f := newFixture(t)
	lacking := func(drop func(*changes.Dependencies)) func() {
		return func() {
			d := f.over(f.records)
			drop(&d)
			changes.New(d, changes.Options{})
		}
	}
	for _, c := range []struct {
		name string
		new  func()
		want string
	}{
		{"database", lacking(func(d *changes.Dependencies) { d.DB = nil }), "changes: New requires a DB"},
		{"tree", lacking(func(d *changes.Dependencies) { d.Tree = nil }), "changes: New requires a Tree"},
		{"groups", lacking(func(d *changes.Dependencies) { d.Groups = nil }), "changes: New requires Groups"},
		{"grants", lacking(func(d *changes.Dependencies) { d.Grants = nil }), "changes: New requires Grants"},
		{"recorder", lacking(func(d *changes.Dependencies) { d.Recorder = nil }), "changes: New requires a Recorder"},
		{"applier", lacking(func(d *changes.Dependencies) { d.Applier = nil }), "changes: New requires an Applier"},
		{"state's tree", func() { changes.State(nil, f.known, f.grants) }, "changes: State requires a Tree"},
		{"state's groups", func() { changes.State(f.records, nil, f.grants) }, "changes: State requires Groups"},
		{"state's grants", func() { changes.State(f.records, f.known, nil) }, "changes: State requires Grants"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != c.want {
					t.Errorf("panic %v, want %q", got, c.want)
				}
			}()
			c.new()
		})
	}
}
