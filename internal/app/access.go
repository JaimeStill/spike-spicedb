package app

import (
	"context"
	"errors"
	"fmt"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/JaimeStill/spike-spicedb/schema"
)

type access struct {
	client *authzed.Client
}

func openAccess(ctx context.Context, endpoint, key string) (*access, error) {
	client, err := authzed.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(presharedKey(key)),
	)
	if err != nil {
		return nil, err
	}
	a := &access{client: client}
	if _, err := client.WriteSchema(ctx, &v1.WriteSchemaRequest{Schema: schema.Text}); err != nil {
		return nil, errors.Join(err, a.close())
	}
	return a, nil
}

type presharedKey string

func (k presharedKey) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(k)}, nil
}

func (presharedKey) RequireTransportSecurity() bool { return false }

func (a *access) close() error {
	return a.client.Close()
}

func (a *access) touch(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	return a.write(ctx, v1.RelationshipUpdate_OPERATION_TOUCH, relationships)
}

func (a *access) remove(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	return a.write(ctx, v1.RelationshipUpdate_OPERATION_DELETE, relationships)
}

func (a *access) write(ctx context.Context, operation v1.RelationshipUpdate_Operation, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	updates := make([]*v1.RelationshipUpdate, len(relationships))
	for i, r := range relationships {
		updates[i] = &v1.RelationshipUpdate{
			Operation:    operation,
			Relationship: r,
		}
	}
	response, err := a.client.WriteRelationships(ctx, &v1.WriteRelationshipsRequest{Updates: updates})
	if err != nil {
		return nil, err
	}
	return response.WrittenAt, nil
}

func (a *access) allowed(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) (bool, error) {
	response, err := a.client.CheckPermission(ctx, &v1.CheckPermissionRequest{
		Consistency: &v1.Consistency{
			Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: freshness},
		},
		Resource:   resource,
		Permission: permission,
		Subject:    subject,
	})
	if err != nil {
		return false, err
	}
	return response.Permissionship == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION, nil
}

func (a *access) allowedAmong(ctx context.Context, freshness *v1.ZedToken, items []*v1.CheckBulkPermissionsRequestItem) (map[question]bool, error) {
	response, err := a.client.CheckBulkPermissions(ctx, &v1.CheckBulkPermissionsRequest{
		Consistency: &v1.Consistency{
			Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: freshness},
		},
		Items: items,
	})
	if err != nil {
		return nil, err
	}
	if len(response.Pairs) != len(items) {
		return nil, fmt.Errorf("%d answers to %d checks", len(response.Pairs), len(items))
	}
	granted := make(map[question]bool, len(items))
	for _, pair := range response.Pairs {
		if failure := pair.GetError(); failure != nil {
			return nil, status.ErrorProto(failure)
		}
		asked := pair.Request
		granted[question{asked.Subject.Object.ObjectId, asked.Permission, asked.Resource.ObjectId}] =
			pair.GetItem().GetPermissionship() == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION
	}
	return granted, nil
}

func relationship(resource *v1.ObjectReference, relation string, subject *v1.SubjectReference) *v1.Relationship {
	return &v1.Relationship{Resource: resource, Relation: relation, Subject: subject}
}

func object(kind, id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: kind, ObjectId: id}
}

func itself(o *v1.ObjectReference) *v1.SubjectReference {
	return &v1.SubjectReference{Object: o}
}

func user(id string) *v1.SubjectReference {
	return itself(object("user", id))
}

func members(group string) *v1.SubjectReference {
	return &v1.SubjectReference{Object: object("group", group), OptionalRelation: "member"}
}
