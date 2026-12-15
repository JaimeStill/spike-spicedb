//go:build integration

package integration_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	"github.com/JaimeStill/spike-spicedb/internal/access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type state struct {
	step     string
	recorded bool
	linked   bool
}

type observer struct {
	t         *testing.T
	directory *v1.ObjectReference
	states    []state
}

func (o *observer) observe(ctx context.Context, step string) {
	o.t.Helper()
	o.states = append(o.states, state{step, o.recorded(ctx), o.linked(ctx)})
}

func (o *observer) recorded(ctx context.Context) bool {
	o.t.Helper()
	ids, err := records.Restricted(ctx)
	if err != nil {
		o.t.Fatal(err)
	}
	return slices.Contains(ids, o.directory.ObjectId)
}

func (o *observer) linked(ctx context.Context) bool {
	o.t.Helper()
	stream, err := client.ReadRelationships(ctx, &v1.ReadRelationshipsRequest{
		Consistency: &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}},
		RelationshipFilter: &v1.RelationshipFilter{
			ResourceType:       o.directory.ObjectType,
			OptionalResourceId: o.directory.ObjectId,
			OptionalRelation:   "access_parent",
		},
	})
	if err != nil {
		o.t.Fatal(err)
	}
	found := false
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return found
		}
		if err != nil {
			o.t.Fatal(err)
		}
		found = true
	}
}

type observedTree struct {
	*tree.Service
	o *observer
}

func (r observedTree) Restrict(ctx context.Context, id string) error {
	r.o.observe(ctx, "PostgreSQL records the restriction")
	return r.Service.Restrict(ctx, id)
}

func (r observedTree) Unrestrict(ctx context.Context, id string) error {
	r.o.observe(ctx, "PostgreSQL removes the restriction")
	return r.Service.Unrestrict(ctx, id)
}

type observedAuthority struct {
	*access.Service
	o *observer
}

func (a observedAuthority) Touch(ctx context.Context, rs []*v1.Relationship) (*v1.ZedToken, error) {
	a.o.observe(ctx, "SpiceDB adds access_parent")
	return a.Service.Touch(ctx, rs)
}

func (a observedAuthority) Delete(ctx context.Context, rs []*v1.Relationship) (*v1.ZedToken, error) {
	a.o.observe(ctx, "SpiceDB removes access_parent")
	return a.Service.Delete(ctx, rs)
}

func TestRestrictThenUnrestrictInTheDocumentedOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	above, err := records.EnsureDirectory(ctx, blobfs.RootID, newID())
	if err != nil {
		t.Fatal(err)
	}
	below, err := records.EnsureDirectory(ctx, above.ID, "restricted")
	if err != nil {
		t.Fatal(err)
	}
	root, p, d := directory(blobfs.RootID), directory(above.ID), directory(below.ID)
	reader := someone("the root's viewer")
	token := write(t, slices.Concat(inheriting(p, root), inheriting(d, p),
		[]*v1.Relationship{relate(root, "viewer", reader.ref)})...)
	o := &observer{t: t, directory: d}
	s := changes.New(observedTree{records, o}, observedAuthority{authority, o})

	expect(t, token, reader, "view", allowed, p, d)
	if o.recorded(ctx) || !o.linked(ctx) {
		t.Fatalf("before: recorded %v, linked %v; want an inheriting directory", o.recorded(ctx), o.linked(ctx))
	}

	token, err = s.Restrict(ctx, below.ID)
	if err != nil {
		t.Fatalf("restrict: %v", err)
	}
	o.observe(ctx, "restricted")
	t.Run("restrict removes access_parent, then records the row", func(t *testing.T) {
		want := []state{
			{"SpiceDB removes access_parent", false, true},
			{"PostgreSQL records the restriction", false, false},
			{"restricted", true, false},
		}
		if !slices.Equal(o.states, want) {
			t.Errorf("states\n%v\nwant\n%v", o.states, want)
		}
		expect(t, token, reader, "view", refused, d)
		expect(t, token, reader, "view", allowed, p)
	})

	o.states = nil
	token, err = s.Unrestrict(ctx, below.ID)
	if err != nil {
		t.Fatalf("unrestrict: %v", err)
	}
	o.observe(ctx, "unrestricted")
	t.Run("unrestrict deletes the row, then adds access_parent", func(t *testing.T) {
		want := []state{
			{"PostgreSQL removes the restriction", true, false},
			{"SpiceDB adds access_parent", false, false},
			{"unrestricted", false, true},
		}
		if !slices.Equal(o.states, want) {
			t.Errorf("states\n%v\nwant\n%v", o.states, want)
		}
		expect(t, token, reader, "view", allowed, p, d)
	})
}
