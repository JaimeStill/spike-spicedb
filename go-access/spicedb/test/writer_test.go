package spicedb_test

import (
	"errors"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

func viewer(subject access.Subject) access.Relationship {
	return access.Relationship{
		Resource: access.Resource{Type: "document", ID: "plan"},
		Relation: "viewer",
		Subject:  subject,
	}
}

var (
	ana = access.Subject{Type: "user", ID: "ana"}
	eng = access.Subject{Type: "group", ID: "eng", Relation: "member"}
)

func conditional(requirement access.Requirement, relationship access.Relationship) access.Write {
	return access.Write{
		Updates:       []access.Update{{Operation: access.Touch, Relationship: viewer(ana)}},
		Preconditions: []access.Precondition{{Requirement: requirement, Relationship: relationship}},
	}
}

func TestWrite_SendsOneRequestAndReturnsItsToken(t *testing.T) {
	s := &standIn{}
	token, err := access.NewRelationships(serve(t, s)).Write(t.Context(), access.Write{
		Updates: []access.Update{
			{Operation: access.Touch, Relationship: viewer(ana)},
			{Operation: access.Delete, Relationship: viewer(eng)},
		},
		Preconditions: []access.Precondition{
			{Requirement: access.MustExist, Relationship: viewer(eng)},
			{Requirement: access.MustNotExist, Relationship: viewer(ana)},
		},
	})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if token != "written-1" {
		t.Errorf("token: got %q, want %q", token, "written-1")
	}
	resource := &v1.ObjectReference{ObjectType: "document", ObjectId: "plan"}
	user := &v1.SubjectReference{Object: &v1.ObjectReference{ObjectType: "user", ObjectId: "ana"}}
	filter := func(kind, id, relation string) *v1.RelationshipFilter {
		return &v1.RelationshipFilter{
			ResourceType:       "document",
			OptionalResourceId: "plan",
			OptionalRelation:   "viewer",
			OptionalSubjectFilter: &v1.SubjectFilter{
				SubjectType:       kind,
				OptionalSubjectId: id,
				OptionalRelation:  &v1.SubjectFilter_RelationFilter{Relation: relation},
			},
		}
	}
	want := &v1.WriteRelationshipsRequest{
		Updates: []*v1.RelationshipUpdate{
			{Operation: v1.RelationshipUpdate_OPERATION_TOUCH, Relationship: &v1.Relationship{Resource: resource, Relation: "viewer", Subject: user}},
			{Operation: v1.RelationshipUpdate_OPERATION_DELETE, Relationship: &v1.Relationship{Resource: resource, Relation: "viewer", Subject: subject()}},
		},
		OptionalPreconditions: []*v1.Precondition{
			{Operation: v1.Precondition_OPERATION_MUST_MATCH, Filter: filter("group", "eng", "member")},
			{Operation: v1.Precondition_OPERATION_MUST_NOT_MATCH, Filter: filter("user", "ana", "")},
		},
	}
	if len(s.writes) != 1 || !s.writes[0].EqualVT(want) {
		t.Errorf("SpiceDB got %v, want one %v", s.writes, want)
	}
}

func TestWrite_NamesOnlyAFailedPrecondition(t *testing.T) {
	cases := map[string]struct {
		err  error
		code codes.Code
		want bool
	}{
		"precondition":       {refusal(t, codes.FailedPrecondition, v1.ErrorReason_ERROR_REASON_WRITE_OR_DELETE_PRECONDITION_FAILURE), codes.FailedPrecondition, true},
		"unknown permission": {refusal(t, codes.FailedPrecondition, v1.ErrorReason_ERROR_REASON_UNKNOWN_RELATION_OR_PERMISSION), codes.FailedPrecondition, false},
		"unknown definition": {refusal(t, codes.FailedPrecondition, v1.ErrorReason_ERROR_REASON_UNKNOWN_DEFINITION), codes.FailedPrecondition, false},
		"no reason":          {status.Error(codes.FailedPrecondition, "refused"), codes.FailedPrecondition, false},
		"wrong key":          {status.Error(codes.PermissionDenied, "invalid preshared key"), codes.PermissionDenied, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			client := serve(t, &standIn{err: c.err})
			_, err := access.NewRelationships(client).Write(t.Context(), conditional(access.MustExist, viewer(ana)))
			if got := errors.Is(err, access.ErrPreconditionFailed); got != c.want {
				t.Errorf("%v: matches ErrPreconditionFailed %v, want %v", err, got, c.want)
			}
			if status.Code(err) != c.code {
				t.Errorf("got %v, want it to wrap %v", err, c.code)
			}
		})
	}
}

func TestWrite_RefusesWhatItCannotSend(t *testing.T) {
	blank := func(change func(*access.Relationship)) access.Write {
		r := viewer(ana)
		change(&r)
		return conditional(access.MustNotExist, r)
	}
	cases := map[string]access.Write{
		"unknown operation":          {Updates: []access.Update{{Relationship: viewer(ana)}}},
		"unknown requirement":        conditional(0, viewer(ana)),
		"precondition resource type": blank(func(r *access.Relationship) { r.Resource.Type = "" }),
		"precondition resource id":   blank(func(r *access.Relationship) { r.Resource.ID = "" }),
		"precondition relation":      blank(func(r *access.Relationship) { r.Relation = "" }),
		"precondition subject type":  blank(func(r *access.Relationship) { r.Subject.Type = "" }),
		"precondition subject id":    blank(func(r *access.Relationship) { r.Subject.ID = "" }),
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			s := &standIn{}
			_, err := access.NewRelationships(serve(t, s)).Write(t.Context(), write)
			if err == nil || errors.Is(err, access.ErrPreconditionFailed) {
				t.Errorf("got %v, want an error other than ErrPreconditionFailed", err)
			}
			if len(s.writes) != 0 {
				t.Errorf("SpiceDB called %d times, want 0", len(s.writes))
			}
		})
	}
}
