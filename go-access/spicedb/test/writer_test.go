package spicedb_test

import (
	"errors"
	"slices"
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

var (
	asResource = &v1.DeleteRelationshipsRequest{RelationshipFilter: &v1.RelationshipFilter{ResourceType: "group", OptionalResourceId: "eng"}}
	asSubject  = &v1.DeleteRelationshipsRequest{RelationshipFilter: &v1.RelationshipFilter{
		OptionalSubjectFilter: &v1.SubjectFilter{SubjectType: "group", OptionalSubjectId: "eng"},
	}}
)

func expectDeletes(t *testing.T, s *standIn, want ...*v1.DeleteRelationshipsRequest) {
	t.Helper()
	if !slices.EqualFunc(s.deletes, want, (*v1.DeleteRelationshipsRequest).EqualVT) {
		t.Errorf("SpiceDB got the deletes %v, want %v", s.deletes, want)
	}
}

func TestClear_DeletesAsResourceThenAsAnySubjectWithNoLimit(t *testing.T) {
	s := &standIn{}
	token, err := access.NewRelationships(serve(t, s)).Clear(t.Context(), access.Resource{Type: "group", ID: "eng"})
	if err != nil || token != "deleted-2" {
		t.Errorf("Clear: got %q, %v, want the second delete's token", token, err)
	}
	expectDeletes(t, s, asResource, asSubject)
}

func TestClear_StopsAtTheDeleteThatFails(t *testing.T) {
	down := status.Error(codes.Unavailable, "down")
	for name, c := range map[string]struct {
		standIn *standIn
		sent    []*v1.DeleteRelationshipsRequest
	}{
		"the first":  {&standIn{err: down}, []*v1.DeleteRelationshipsRequest{asResource}},
		"the second": {&standIn{asSubjectErr: down}, []*v1.DeleteRelationshipsRequest{asResource, asSubject}},
	} {
		t.Run(name, func(t *testing.T) {
			token, err := access.NewRelationships(serve(t, c.standIn)).Clear(t.Context(), access.Resource{Type: "group", ID: "eng"})
			if status.Code(err) != codes.Unavailable || token != "" {
				t.Errorf("Clear: got %q, %v, want no token and Unavailable", token, err)
			}
			expectDeletes(t, c.standIn, c.sent...)
		})
	}
}

func TestWriteAndClear_TellAnOutageFromARefusal(t *testing.T) {
	for code, want := range map[codes.Code]bool{
		codes.Unavailable:        true,
		codes.DeadlineExceeded:   true,
		codes.ResourceExhausted:  true,
		codes.Internal:           true,
		codes.Unknown:            true,
		codes.Aborted:            false,
		codes.Canceled:           false,
		codes.FailedPrecondition: false,
		codes.InvalidArgument:    false,
		codes.PermissionDenied:   false,
		codes.Unauthenticated:    false,
	} {
		t.Run(code.String(), func(t *testing.T) {
			failure := status.Error(code, "failed")
			for operation, run := range map[string]func() error{
				"Write": func() error {
					_, err := access.NewRelationships(serve(t, &standIn{err: failure})).Write(t.Context(), access.Write{Updates: []access.Update{{Operation: access.Touch, Relationship: viewer(ana)}}})
					return err
				},
				"Clear, as the resource": func() error {
					_, err := access.NewRelationships(serve(t, &standIn{err: failure})).Clear(t.Context(), access.Resource{Type: "group", ID: "eng"})
					return err
				},
				"Clear, as the subject": func() error {
					_, err := access.NewRelationships(serve(t, &standIn{asSubjectErr: failure})).Clear(t.Context(), access.Resource{Type: "group", ID: "eng"})
					return err
				},
			} {
				err := run()
				if errors.Is(err, access.ErrUnavailable) != want || status.Code(err) != code {
					t.Errorf("%s: got %v, want one that wraps %v and matches ErrUnavailable: %v", operation, err, code, want)
				}
			}
		})
	}
}

func TestClear_RefusesAnIncompleteObjectBeforeAnyCall(t *testing.T) {
	for name, object := range map[string]access.Resource{"no type": {ID: "eng"}, "no id": {Type: "group"}} {
		t.Run(name, func(t *testing.T) {
			s := &standIn{}
			if _, err := serve(t, s).Clear(t.Context(), object); !errors.Is(err, access.ErrIncompleteObject) {
				t.Errorf("got %v, want ErrIncompleteObject", err)
			}
			expectDeletes(t, s)
		})
	}
}
