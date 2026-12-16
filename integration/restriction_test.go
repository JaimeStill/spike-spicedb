//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-messaging/outbox"
	messagingpg "github.com/standards-lab/go-messaging/postgres"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/relay"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type links struct {
	recorded bool
	linked   bool
}

var (
	inherits   = links{recorded: false, linked: true}
	restricted = links{recorded: true, linked: false}
)

type applier interface {
	changes.Applier
	relay.Applier
}

type subject struct {
	t        *testing.T
	records  *tree.Service
	known    *groups.Service
	grants   *sharing.Service
	pool     *sql.DB
	box      *outbox.Outbox
	recorder *event.Recorder[*sqlate.Tx]
	root     *v1.ObjectReference
	above    *v1.ObjectReference
	below    *v1.ObjectReference
	reader   party
}

const (
	firstVersion     = int64(1)
	firstFileVersion = int64(2)
)

func restrict(service *changes.Service, ctx context.Context, id string) (string, error) {
	return service.Restrict(ctx, id, firstVersion)
}

func unrestrict(service *changes.Service, ctx context.Context, id string) (string, error) {
	return service.Unrestrict(ctx, id, firstVersion)
}

func longAgo() time.Time { return time.Now().Add(-time.Hour) }

func newSubject(t *testing.T) *subject {
	t.Helper()
	records, pool := openTree(t)
	box, err := outbox.New(messagingpg.Outbox())
	if err != nil {
		t.Fatal(err)
	}
	sharer, err := sharing.New(records.DB(), access.NewInspector(provider))
	if err != nil {
		t.Fatal(err)
	}
	known, err := groups.New(records.DB())
	if err != nil {
		t.Fatal(err)
	}
	s := &subject{
		t:        t,
		records:  records,
		known:    known,
		grants:   sharer,
		pool:     pool,
		box:      box,
		recorder: event.NewRecorder(box.Sink(), "integration", event.Options{Clock: longAgo}),
		root:     directory(blobfs.RootID),
		reader:   someone("the root's viewer"),
	}
	above, err := s.records.EnsureDirectory(t.Context(), blobfs.RootID, "above")
	if err != nil {
		t.Fatal(err)
	}
	below, err := s.records.EnsureDirectory(t.Context(), above.ID, "below")
	if err != nil {
		t.Fatal(err)
	}
	s.above, s.below = directory(above.ID), directory(below.ID)
	token := write(t, slices.Concat(inheriting(s.above, s.root), inheriting(s.below, s.above),
		[]*v1.Relationship{relate(s.root, "viewer", s.reader.ref)})...)
	expect(t, token, s.reader, "view", allowed, s.above, s.below)
	s.expectLinks(inherits)
	return s
}

func (s *subject) accessParent() *v1.Relationship {
	return relate(s.below, "access_parent", itself(s.above))
}

func (s *subject) inherited() access.Relationship {
	return access.Relationship{
		Resource: s.item(),
		Relation: "access_parent",
		Subject:  access.Subject{Type: s.above.ObjectType, ID: s.above.ObjectId},
	}
}

func (s *subject) item() access.Resource {
	return access.Resource{Type: s.below.ObjectType, ID: s.below.ObjectId}
}

func (s *subject) applier(writer access.Writer) applier {
	return s.applierWith(writer, accesspg.Options{Timeout: failsafe})
}

func (s *subject) applierWith(writer access.Writer, opts accesspg.Options) applier {
	return accesspg.New(s.records.DB(), access.NewRelationships(writer), changes.State(s.records, s.known, s.grants), opts)
}

func (s *subject) applierOver(records changes.Tree, known changes.Groups, writer access.Writer) applier {
	return accesspg.New(s.records.DB(), access.NewRelationships(writer), changes.State(records, known, s.grants), accesspg.Options{Timeout: failsafe})
}

func (s *subject) service(applier changes.Applier) *changes.Service {
	return changes.New(s.dependencies(s.records, s.recorder, applier), changes.Options{})
}

func (s *subject) dependencies(over changes.Tree, recorder *changes.Recorder, applier changes.Applier) changes.Dependencies {
	return changes.Dependencies{DB: s.records.DB(), Tree: over, Groups: s.known, Grants: s.grants, Recorder: recorder, Applier: applier}
}

func (s *subject) links() links {
	s.t.Helper()
	ids, err := s.records.Restricted(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	_, linked := relationsOf(s.t, s.below)["access_parent"]
	return links{recorded: slices.Contains(ids, s.below.ObjectId), linked: linked}
}

func (s *subject) expectLinks(want links) {
	s.t.Helper()
	if got := s.links(); got != want {
		s.t.Errorf("recorded as restricted %v, access_parent present %v; want %v, %v", got.recorded, got.linked, want.recorded, want.linked)
	}
}

func (s *subject) events() []accesspg.Change {
	s.t.Helper()
	rows, err := s.records.DB().QueryContext(s.t.Context(), "SELECT header, data FROM messaging_outbox ORDER BY seq")
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var recorded []accesspg.Change
	for rows.Next() {
		var encoded, data []byte
		if err := rows.Scan(&encoded, &data); err != nil {
			s.t.Fatal(err)
		}
		var header event.Header
		if err := json.Unmarshal(encoded, &header); err != nil {
			s.t.Fatal(err)
		}
		e, err := event.Decode(header, data)
		if err != nil {
			s.t.Fatal(err)
		}
		var change accesspg.Change
		if err := json.Unmarshal(e.Data, &change); err != nil {
			s.t.Fatal(err)
		}
		recorded = append(recorded, change)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	return recorded
}

func (s *subject) expectEvents(want ...accesspg.Change) {
	s.t.Helper()
	if got := s.events(); !reflect.DeepEqual(got, want) {
		s.t.Errorf("events %+v, want %+v", got, want)
	}
}

func (s *subject) restriction() accesspg.Change {
	return accesspg.Change{Item: s.item(), Left: []access.Relationship{s.inherited()}}
}

func (s *subject) lifting() accesspg.Change {
	return accesspg.Change{Item: s.item()}
}

type hookedWriter struct {
	access.Writer
	before func() error
}

func (w hookedWriter) Write(ctx context.Context, write access.Write) (string, error) {
	if err := w.before(); err != nil {
		return "", err
	}
	return w.Writer.Write(ctx, write)
}

type hookedApplier struct {
	changes.Applier
	before func() error
}

func (a hookedApplier) Apply(ctx context.Context, change accesspg.Change) (string, error) {
	if err := a.before(); err != nil {
		return "", err
	}
	return a.Applier.Apply(ctx, change)
}

func TestRestrictAndUnrestrictCommitBeforeSpiceDBIsWritten(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	var seen []links
	service := s.service(s.applier(hookedWriter{provider, func() error {
		seen = append(seen, s.links())
		return nil
	}}))

	token, err := restrict(service, t.Context(), s.below.ObjectId)
	if err != nil {
		t.Fatalf("restrict: %v", err)
	}
	if want := []links{{recorded: true, linked: true}}; !slices.Equal(seen, want) {
		t.Errorf("before restrict's SpiceDB writes %+v, want %+v", seen, want)
	}
	s.expectLinks(restricted)
	s.expectEvents(s.restriction())
	expect(t, zedToken(token), s.reader, "view", refused, s.below)
	expect(t, zedToken(token), s.reader, "view", allowed, s.above)

	seen = nil
	token, err = unrestrict(service, t.Context(), s.below.ObjectId)
	if err != nil {
		t.Fatalf("unrestrict: %v", err)
	}
	if want := []links{{recorded: false, linked: false}}; !slices.Equal(seen, want) {
		t.Errorf("before unrestrict's SpiceDB writes %+v, want %+v", seen, want)
	}
	s.expectLinks(inherits)
	s.expectEvents(s.restriction(), s.lifting())
	expect(t, zedToken(token), s.reader, "view", allowed, s.above, s.below)
}

func TestAChangeAlreadyMadeIsRecordedAndAppliedAgain(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	service := s.service(s.applier(provider))

	remove(t, s.accessParent())
	token, err := unrestrict(service, t.Context(), s.below.ObjectId)
	if err != nil {
		t.Fatalf("unrestrict an inheriting directory: %v", err)
	}
	s.expectLinks(inherits)
	s.expectEvents(s.lifting())
	expect(t, zedToken(token), s.reader, "view", allowed, s.below)

	if _, err := restrict(service, t.Context(), s.below.ObjectId); err != nil {
		t.Fatalf("restrict: %v", err)
	}
	write(t, s.accessParent())
	token, err = restrict(service, t.Context(), s.below.ObjectId)
	if err != nil {
		t.Fatalf("restrict a restricted directory: %v", err)
	}
	s.expectLinks(restricted)
	s.expectEvents(s.lifting(), s.restriction(), s.restriction())
	expect(t, zedToken(token), s.reader, "view", refused, s.below)
}

func TestARefusedChangeLeavesNoEvent(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	service := s.service(s.applier(provider))
	missing := newID()
	for name, run := range map[string]func(*changes.Service, context.Context, string) (string, error){
		"restrict":   restrict,
		"unrestrict": unrestrict,
	} {
		if _, err := run(service, t.Context(), blobfs.RootID); !errors.Is(err, changes.ErrRoot) {
			t.Errorf("%s the root: %v, want changes.ErrRoot", name, err)
		}
		if _, err := run(service, t.Context(), missing); !errors.Is(err, blobfs.ErrNotFound) {
			t.Errorf("%s a missing directory: %v, want blobfs.ErrNotFound", name, err)
		}
	}
	if err := s.records.Restrict(t.Context(), s.records.DB(), missing); !errors.Is(err, blobfs.ErrNotFound) {
		t.Errorf("record the restriction of a missing directory: %v, want blobfs.ErrNotFound", err)
	}
	s.expectEvents()
}

func TestAChangeSpiceDBRefusesIsRecordedNotYetApplied(t *testing.T) {
	t.Parallel()
	cause := errors.New("SpiceDB is unreachable")
	for _, c := range []struct {
		name    string
		start   func(*changes.Service, context.Context, string) (string, error)
		run     func(*changes.Service, context.Context, string) (string, error)
		partway links
		readers outcome
		end     links
	}{
		{"a restrict leaves the readers above allowed", nil, restrict,
			links{recorded: true, linked: true}, allowed, restricted},
		{"an unrestrict leaves them refused", restrict, unrestrict,
			links{recorded: false, linked: false}, refused, inherits},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			working := s.service(s.applier(provider))
			if c.start != nil {
				if _, err := c.start(working, t.Context(), s.below.ObjectId); err != nil {
					t.Fatal(err)
				}
			}
			before := len(s.events())
			failing := s.service(s.applier(hookedWriter{provider, func() error { return cause }}))
			token, err := c.run(failing, t.Context(), s.below.ObjectId)
			if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, cause) || token != "" {
				t.Errorf("%q, %v, want no token and changes.ErrNotApplied wrapping %v", token, err, cause)
			}
			s.expectLinks(c.partway)
			expect(t, write(t, relate(s.root, "viewer", user(newID()))), s.reader, "view", c.readers, s.below)
			if got := len(s.events()) - before; got != 1 {
				t.Errorf("the change left %d events, want 1", got)
			}

			if _, err := c.run(working, t.Context(), s.below.ObjectId); err != nil {
				t.Fatalf("run again: %v", err)
			}
			s.expectLinks(c.end)
		})
	}
}

func TestADirectoryDeletedBeforeTheApply(t *testing.T) {
	t.Parallel()
	deleting := func(s *subject) *changes.Service {
		return s.service(hookedApplier{s.applier(provider), func() error {
			_, err := s.records.DB().ExecContext(s.t.Context(), "DELETE FROM blobfs_directory WHERE id = $1", s.below.ObjectId)
			return err
		}})
	}
	t.Run("restrict removes the link it ended", func(t *testing.T) {
		t.Parallel()
		s := newSubject(t)
		token, err := restrict(deleting(s), t.Context(), s.below.ObjectId)
		if err != nil {
			t.Fatalf("restrict: %v", err)
		}
		s.expectLinks(links{recorded: false, linked: false})
		expect(t, zedToken(token), s.reader, "view", refused, s.below)
	})
	t.Run("unrestrict has nothing to write and is not found", func(t *testing.T) {
		t.Parallel()
		s := newSubject(t)
		token, err := unrestrict(deleting(s), t.Context(), s.below.ObjectId)
		if !errors.Is(err, blobfs.ErrNotFound) || errors.Is(err, changes.ErrNotApplied) || token != "" {
			t.Errorf("%q, %v, want no token and blobfs.ErrNotFound alone", token, err)
		}
		s.expectEvents(s.lifting())
	})
}
