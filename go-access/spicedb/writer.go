package spicedb

import (
	"context"
	"fmt"
	"slices"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Write applies the write in one WriteRelationships and returns its
// ZedToken. A write SpiceDB refuses for its precondition matches
// access.ErrPreconditionFailed, and one it doesn't answer, as [Client.Clear]
// tells them apart, access.ErrUnavailable; every other failure is SpiceDB's
// own. A
// precondition on a relationship with an empty type, id, or relation is an
// error before any call, because SpiceDB would match any value there; the
// subject's relation may be empty and then matches only the subject itself.
func (c *Client) Write(ctx context.Context, write access.Write) (string, error) {
	request := &v1.WriteRelationshipsRequest{
		Updates:               make([]*v1.RelationshipUpdate, len(write.Updates)),
		OptionalPreconditions: make([]*v1.Precondition, len(write.Preconditions)),
	}
	for i, u := range write.Updates {
		operation, err := operationOf(u.Operation)
		if err != nil {
			return "", err
		}
		request.Updates[i] = &v1.RelationshipUpdate{Operation: operation, Relationship: relationship(u.Relationship)}
	}
	for i, p := range write.Preconditions {
		precondition, err := preconditionOf(p)
		if err != nil {
			return "", err
		}
		request.OptionalPreconditions[i] = precondition
	}
	response, err := c.api.WriteRelationships(ctx, request)
	if preconditionFailed(err) {
		return "", fmt.Errorf("spicedb: write relationships: %w: %w", access.ErrPreconditionFailed, err)
	}
	if err != nil {
		return "", fmt.Errorf("spicedb: write relationships: %w", unanswered(err))
	}
	return response.GetWrittenAt().GetToken(), nil
}

// Clear removes the object's relationships with two DeleteRelationships, first
// those where it is the resource, then those where it is the subject of any
// resource type and relation, and returns the second's ZedToken. Neither
// sets a limit, so each removes all it matches in one transaction, however
// many. After an error from the first, every relationship may remain; after
// one from the second, at most those where the object is the subject do.
// SpiceDB may apply a delete whose answer is lost, so fewer may remain than
// the error suggests. Repeating Clear removes the rest.
//
// SpiceDB refuses a type its schema doesn't define. A failure matches
// access.ErrUnavailable when its code says that SpiceDB can't answer anyone: it
// is unreachable, out of time, or overloaded, or its datastore failed, which it
// reports as Internal or Unknown. A refusal of the key is not one. An object with an empty
// type or id matches access.ErrIncompleteObject before any call, because
// SpiceDB would match any value there.
func (c *Client) Clear(ctx context.Context, object access.Resource) (string, error) {
	if object.Type == "" || object.ID == "" {
		return "", fmt.Errorf("spicedb: clear: %w: %+v", access.ErrIncompleteObject, object)
	}
	asResource := &v1.RelationshipFilter{ResourceType: object.Type, OptionalResourceId: object.ID}
	if _, err := c.api.DeleteRelationships(ctx, &v1.DeleteRelationshipsRequest{RelationshipFilter: asResource}); err != nil {
		return "", fmt.Errorf("spicedb: delete relationships of the resource: %w", unanswered(err))
	}
	asSubject := &v1.RelationshipFilter{
		OptionalSubjectFilter: &v1.SubjectFilter{SubjectType: object.Type, OptionalSubjectId: object.ID},
	}
	response, err := c.api.DeleteRelationships(ctx, &v1.DeleteRelationshipsRequest{RelationshipFilter: asSubject})
	if err != nil {
		return "", fmt.Errorf("spicedb: delete relationships of the subject: %w", unanswered(err))
	}
	return response.GetDeletedAt().GetToken(), nil
}

func unanswered(err error) error {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Internal, codes.Unknown:
		return fmt.Errorf("%w: %w", access.ErrUnavailable, err)
	}
	return err
}

func preconditionFailed(err error) bool {
	for _, detail := range status.Convert(err).Details() {
		info, ok := detail.(*errdetails.ErrorInfo)
		if ok && info.GetReason() == v1.ErrorReason_ERROR_REASON_WRITE_OR_DELETE_PRECONDITION_FAILURE.String() {
			return true
		}
	}
	return false
}

func relationship(r access.Relationship) *v1.Relationship {
	return &v1.Relationship{
		Resource: object(r.Resource.Type, r.Resource.ID),
		Relation: r.Relation,
		Subject:  subject(r.Subject),
	}
}

func operationOf(operation access.Operation) (v1.RelationshipUpdate_Operation, error) {
	switch operation {
	case access.Touch:
		return v1.RelationshipUpdate_OPERATION_TOUCH, nil
	case access.Delete:
		return v1.RelationshipUpdate_OPERATION_DELETE, nil
	default:
		return 0, fmt.Errorf("spicedb: unknown operation %d", operation)
	}
}

func preconditionOf(precondition access.Precondition) (*v1.Precondition, error) {
	var operation v1.Precondition_Operation
	switch precondition.Requirement {
	case access.MustExist:
		operation = v1.Precondition_OPERATION_MUST_MATCH
	case access.MustNotExist:
		operation = v1.Precondition_OPERATION_MUST_NOT_MATCH
	default:
		return nil, fmt.Errorf("spicedb: unknown requirement %d", precondition.Requirement)
	}
	r := precondition.Relationship
	if slices.Contains([]string{r.Resource.Type, r.Resource.ID, r.Relation, r.Subject.Type, r.Subject.ID}, "") {
		return nil, fmt.Errorf("spicedb: incomplete precondition relationship %+v", r)
	}
	return &v1.Precondition{
		Operation: operation,
		Filter: &v1.RelationshipFilter{
			ResourceType:       r.Resource.Type,
			OptionalResourceId: r.Resource.ID,
			OptionalRelation:   r.Relation,
			OptionalSubjectFilter: &v1.SubjectFilter{
				SubjectType:       r.Subject.Type,
				OptionalSubjectId: r.Subject.ID,
				OptionalRelation:  &v1.SubjectFilter_RelationFilter{Relation: r.Subject.Relation},
			},
		},
	}, nil
}
