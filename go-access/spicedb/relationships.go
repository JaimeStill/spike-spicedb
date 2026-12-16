package spicedb

import (
	"context"
	"errors"
	"fmt"
	"io"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// ReadRelationships returns one page of the inspection from SpiceDB's
// ReadRelationships, continuing from SpiceDB's cursor, which it returns as the
// page's Token. A continued read answers at its first page's revision, even
// when fully consistent. A relationship comes back without its caveat or
// expiration.
//
// SpiceDB refuses a cursor under any limit but the one it was issued at, so
// every request asks for Limits.MaxRelationships, and the Client stops the
// stream once it has the page and the relationship that shows whether another
// follows. A cursor SpiceDB can't read, or whose revision is past its garbage
// collection window, matches access.ErrInvalidToken. A resource with an empty
// type or id is an error before any call, because SpiceDB would match any
// value there.
func (c *Client) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	if inspection.Resource.Type == "" || inspection.Resource.ID == "" {
		return access.RelationshipPage{}, fmt.Errorf("spicedb: incomplete resource %+v", inspection.Resource)
	}
	consistency, err := consistencyOf(freshness)
	if err != nil {
		return access.RelationshipPage{}, err
	}
	request := &v1.ReadRelationshipsRequest{
		Consistency: consistency,
		RelationshipFilter: &v1.RelationshipFilter{
			ResourceType:       inspection.Resource.Type,
			OptionalResourceId: inspection.Resource.ID,
			OptionalRelation:   inspection.Relation,
		},
		OptionalLimit: maxRelationships,
	}
	if inspection.Token != "" {
		request.OptionalCursor = &v1.Cursor{Token: inspection.Token}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.api.ReadRelationships(ctx, request)
	if err != nil {
		return access.RelationshipPage{}, fmt.Errorf("spicedb: read relationships: %w", err)
	}
	var page access.RelationshipPage
	var last string
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if inspection.Token != "" && cursorRefused(err) {
			return access.RelationshipPage{}, fmt.Errorf("spicedb: read relationships: %w: %w", access.ErrInvalidToken, err)
		}
		if err != nil {
			return access.RelationshipPage{}, fmt.Errorf("spicedb: read relationships: %w", err)
		}
		if len(page.Relationships) == inspection.Limit {
			page.Token = last
			return page, nil
		}
		page.Relationships = append(page.Relationships, relationshipOf(response.GetRelationship()))
		if last = response.GetAfterResultCursor().GetToken(); last == "" {
			return access.RelationshipPage{}, errors.New("spicedb: read relationships: no cursor after a relationship")
		}
	}
	if len(page.Relationships) == maxRelationships {
		page.Token = last
	}
	return page, nil
}

func cursorRefused(err error) bool {
	s := status.Convert(err)
	if s.Code() == codes.OutOfRange {
		return true
	}
	for _, detail := range s.Details() {
		info, ok := detail.(*errdetails.ErrorInfo)
		if ok && info.GetReason() == v1.ErrorReason_ERROR_REASON_INVALID_CURSOR.String() {
			return true
		}
	}
	return false
}

func relationshipOf(r *v1.Relationship) access.Relationship {
	held := r.GetSubject()
	return access.Relationship{
		Resource: access.Resource{Type: r.GetResource().GetObjectType(), ID: r.GetResource().GetObjectId()},
		Relation: r.GetRelation(),
		Subject: access.Subject{
			Type:     held.GetObject().GetObjectType(),
			ID:       held.GetObject().GetObjectId(),
			Relation: held.GetOptionalRelation(),
		},
	}
}
