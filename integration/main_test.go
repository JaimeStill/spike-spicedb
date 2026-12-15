//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"uuid"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/JaimeStill/spike-spicedb/schema"
)

var client *authzed.Client

func TestMain(m *testing.M) {
	c, err := connect(context.Background())
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "integration:", err)
		os.Exit(1)
	}
	client = c
	code := m.Run()
	if err := client.Close(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "integration: close the client:", err)
		code = 1
	}
	os.Exit(code)
}

func connect(ctx context.Context) (*authzed.Client, error) {
	endpoint, key := os.Getenv("SPICEDB_ENDPOINT"), os.Getenv("SPICEDB_KEY")
	if endpoint == "" || key == "" {
		return nil, errors.New("SPICEDB_ENDPOINT and SPICEDB_KEY are unset; run the suite with `mise run test:integration`")
	}
	c, err := authzed.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(presharedKey(key)),
	)
	if err != nil {
		return nil, err
	}
	if _, err := c.WriteSchema(ctx, &v1.WriteSchemaRequest{Schema: schema.Text}); err != nil {
		return nil, errors.Join(fmt.Errorf("write the schema: %w", err), c.Close())
	}
	return c, nil
}

type presharedKey string

func (k presharedKey) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(k)}, nil
}

func (presharedKey) RequireTransportSecurity() bool { return false }

func newID() string {
	return uuid.New().String()
}

func write(t *testing.T, relationships ...*v1.Relationship) *v1.ZedToken {
	t.Helper()
	updates := make([]*v1.RelationshipUpdate, len(relationships))
	for i, r := range relationships {
		updates[i] = &v1.RelationshipUpdate{Operation: v1.RelationshipUpdate_OPERATION_TOUCH, Relationship: r}
	}
	response, err := client.WriteRelationships(t.Context(), &v1.WriteRelationshipsRequest{Updates: updates})
	if err != nil {
		t.Fatalf("write %d relationships: %v", len(relationships), err)
	}
	return response.WrittenAt
}

type outcome int

const (
	allowed outcome = iota
	refused
	tooDeep
)

func (o outcome) String() string {
	switch o {
	case allowed:
		return "allowed"
	case refused:
		return "refused"
	case tooDeep:
		return "depth exceeded"
	}
	return fmt.Sprintf("outcome(%d)", int(o))
}

func ask(t *testing.T, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) outcome {
	t.Helper()
	response, err := client.CheckPermission(t.Context(), &v1.CheckPermissionRequest{
		Consistency: &v1.Consistency{
			Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: freshness},
		},
		Resource:   resource,
		Permission: permission,
		Subject:    subject,
	})
	if depthExceeded(err) {
		return tooDeep
	}
	if err != nil {
		t.Fatalf("check %s on %s:%s: %v", permission, resource.ObjectType, resource.ObjectId, err)
	}
	switch response.Permissionship {
	case v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION:
		return allowed
	case v1.CheckPermissionResponse_PERMISSIONSHIP_NO_PERMISSION:
		return refused
	}
	t.Fatalf("check %s on %s:%s: permissionship %v", permission, resource.ObjectType, resource.ObjectId, response.Permissionship)
	return refused
}

func depthExceeded(err error) bool {
	s, ok := status.FromError(err)
	if !ok || s.Code() != codes.FailedPrecondition {
		return false
	}
	for _, detail := range s.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok &&
			info.Reason == v1.ErrorReason_ERROR_REASON_MAXIMUM_DEPTH_EXCEEDED.String() {
			return true
		}
	}
	return false
}

func relate(resource *v1.ObjectReference, relation string, subject *v1.SubjectReference) *v1.Relationship {
	return &v1.Relationship{Resource: resource, Relation: relation, Subject: subject}
}

func directory(id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: "directory", ObjectId: id}
}

func file(id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: "file", ObjectId: id}
}

func group(id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: "group", ObjectId: id}
}

func user(id string) *v1.SubjectReference {
	return &v1.SubjectReference{Object: &v1.ObjectReference{ObjectType: "user", ObjectId: id}}
}

func itself(o *v1.ObjectReference) *v1.SubjectReference {
	return &v1.SubjectReference{Object: o}
}

func members(id string) *v1.SubjectReference {
	return &v1.SubjectReference{Object: group(id), OptionalRelation: "member"}
}
