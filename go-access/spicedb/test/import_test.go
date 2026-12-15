package spicedb_test

import (
	"fmt"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
)

func viewers(count int) []access.Relationship {
	relationships := make([]access.Relationship, count)
	for i := range relationships {
		relationships[i] = viewer(access.Subject{Type: "user", ID: fmt.Sprint("user-", i)})
	}
	return relationships
}

func subjects(relationships []*v1.Relationship) []string {
	var ids []string
	for _, r := range relationships {
		ids = append(ids, r.Subject.Object.ObjectId)
	}
	return ids
}

func touched(t *testing.T, request *v1.WriteRelationshipsRequest) []string {
	t.Helper()
	var relationships []*v1.Relationship
	for _, u := range request.Updates {
		if u.Operation != v1.RelationshipUpdate_OPERATION_TOUCH {
			t.Errorf("operation: got %v, want TOUCH", u.Operation)
		}
		relationships = append(relationships, u.Relationship)
	}
	return subjects(relationships)
}

func TestImport_SendsBatchesAndTouchesForAToken(t *testing.T) {
	s := &standIn{}
	got, err := serve(t, s).Import(t.Context(), viewers(2_500))
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if want := (spicedb.Imported{Token: "written-1"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	var sizes []int
	var sent []string
	for _, request := range s.imports {
		sizes = append(sizes, len(request.Relationships))
		sent = append(sent, subjects(request.Relationships)...)
	}
	if want := []int{1_000, 1_000, 500}; !slices.Equal(sizes, want) {
		t.Errorf("import batches: got %v, want %v", sizes, want)
	}
	for i, id := range sent {
		if want := fmt.Sprint("user-", i); id != want {
			t.Fatalf("imported relationship %d: got %s, want %s", i, id, want)
		}
	}
	if len(s.writes) != 1 {
		t.Fatalf("SpiceDB got %d writes, want 1", len(s.writes))
	}
	if got, want := touched(t, s.writes[0]), []string{"user-2499"}; !slices.Equal(got, want) {
		t.Errorf("touched for a token: got %v, want %v", got, want)
	}
}

func TestImport_TouchesWhenSpiceDBHoldsOne(t *testing.T) {
	s := &standIn{importErr: status.Error(codes.AlreadyExists, "duplicate relationship")}
	got, err := serve(t, s).Import(t.Context(), viewers(2_500))
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if want := (spicedb.Imported{Token: "written-3", Touched: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	var ids []string
	for _, request := range s.writes {
		ids = append(ids, touched(t, request)...)
	}
	if len(ids) != 2_500 {
		t.Fatalf("touched %d relationships, want 2500", len(ids))
	}
	for i, id := range ids {
		if want := fmt.Sprint("user-", i); id != want {
			t.Fatalf("touched relationship %d: got %s, want %s", i, id, want)
		}
	}
}

func TestImport_WrapsAnyOtherFailure(t *testing.T) {
	s := &standIn{importErr: status.Error(codes.FailedPrecondition, "unknown relation")}
	got, err := serve(t, s).Import(t.Context(), viewers(1))
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("got %v, want FailedPrecondition", err)
	}
	if got != (spicedb.Imported{}) {
		t.Errorf("got %+v, want the zero Imported", got)
	}
	if len(s.writes) != 0 {
		t.Errorf("SpiceDB got %d writes, want 0", len(s.writes))
	}
}

func TestImport_OfNothingCallsNothing(t *testing.T) {
	s := &standIn{}
	got, err := serve(t, s).Import(t.Context(), nil)
	if err != nil || got != (spicedb.Imported{}) {
		t.Errorf("got %+v, %v, want the zero Imported", got, err)
	}
	if len(s.keys) != 0 {
		t.Errorf("SpiceDB called %d times, want 0", len(s.keys))
	}
}
