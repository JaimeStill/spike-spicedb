package spicedb_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	rpcstatus "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
)

const key = "stand-in"

type standIn struct {
	v1.UnimplementedPermissionsServiceServer
	v1.UnimplementedSchemaServiceServer

	err          error
	failures     map[string]*rpcstatus.Status
	dropPairs    int
	found        []*v1.LookupResourcesResponse
	held         []*v1.ReadRelationshipsResponse
	importErr    error
	asSubjectErr error

	mu      sync.Mutex
	keys    []string
	checks  []*v1.CheckPermissionRequest
	bulks   []*v1.CheckBulkPermissionsRequest
	lookups []*v1.LookupResourcesRequest
	reads   []*v1.ReadRelationshipsRequest
	writes  []*v1.WriteRelationshipsRequest
	schemas []string
	deletes []*v1.DeleteRelationshipsRequest
	imports []*v1.ImportBulkRelationshipsRequest
}

func (s *standIn) record(ctx context.Context, keep func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	keep()
	md, _ := metadata.FromIncomingContext(ctx)
	s.keys = append(s.keys, md.Get("authorization")...)
	return s.err
}

func permissionship(resource string) v1.CheckPermissionResponse_Permissionship {
	switch {
	case strings.HasPrefix(resource, "allowed"):
		return v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION
	case strings.HasPrefix(resource, "conditional"):
		return v1.CheckPermissionResponse_PERMISSIONSHIP_CONDITIONAL_PERMISSION
	default:
		return v1.CheckPermissionResponse_PERMISSIONSHIP_NO_PERMISSION
	}
}

func (s *standIn) CheckPermission(ctx context.Context, request *v1.CheckPermissionRequest) (*v1.CheckPermissionResponse, error) {
	if err := s.record(ctx, func() { s.checks = append(s.checks, request) }); err != nil {
		return nil, err
	}
	return &v1.CheckPermissionResponse{Permissionship: permissionship(request.Resource.ObjectId)}, nil
}

func (s *standIn) CheckBulkPermissions(ctx context.Context, request *v1.CheckBulkPermissionsRequest) (*v1.CheckBulkPermissionsResponse, error) {
	var call int
	if err := s.record(ctx, func() { s.bulks = append(s.bulks, request); call = len(s.bulks) }); err != nil {
		return nil, err
	}
	response := &v1.CheckBulkPermissionsResponse{CheckedAt: &v1.ZedToken{Token: fmt.Sprint("checked-", call)}}
	for _, item := range request.Items[s.dropPairs:] {
		pair := &v1.CheckBulkPermissionsPair{Request: item}
		if failure, ok := s.failures[item.Resource.ObjectId]; ok {
			pair.Response = &v1.CheckBulkPermissionsPair_Error{Error: failure}
		} else {
			pair.Response = &v1.CheckBulkPermissionsPair_Item{Item: &v1.CheckBulkPermissionsResponseItem{
				Permissionship: permissionship(item.Resource.ObjectId),
			}}
		}
		response.Pairs = append(response.Pairs, pair)
	}
	return response, nil
}

func (s *standIn) LookupResources(request *v1.LookupResourcesRequest, stream v1.PermissionsService_LookupResourcesServer) error {
	if err := s.record(stream.Context(), func() { s.lookups = append(s.lookups, request) }); err != nil {
		return err
	}
	start := 0
	for i, response := range s.found {
		if request.OptionalCursor != nil && response.AfterResultCursor.GetToken() == request.OptionalCursor.Token {
			start = i + 1
		}
	}
	for _, response := range s.found[start:min(start+int(request.OptionalLimit), len(s.found))] {
		if err := stream.Send(response); err != nil {
			return err
		}
	}
	return nil
}

func (s *standIn) ReadRelationships(request *v1.ReadRelationshipsRequest, stream v1.PermissionsService_ReadRelationshipsServer) error {
	if err := s.record(stream.Context(), func() { s.reads = append(s.reads, request) }); err != nil {
		return err
	}
	start := 0
	for i, response := range s.held {
		if request.OptionalCursor != nil && response.AfterResultCursor.GetToken() == request.OptionalCursor.Token {
			start = i + 1
		}
	}
	for _, response := range s.held[start:min(start+int(request.OptionalLimit), len(s.held))] {
		if err := stream.Send(response); err != nil {
			return err
		}
	}
	return nil
}

func (s *standIn) WriteRelationships(ctx context.Context, request *v1.WriteRelationshipsRequest) (*v1.WriteRelationshipsResponse, error) {
	var call int
	if err := s.record(ctx, func() { s.writes = append(s.writes, request); call = len(s.writes) }); err != nil {
		return nil, err
	}
	return &v1.WriteRelationshipsResponse{WrittenAt: &v1.ZedToken{Token: fmt.Sprint("written-", call)}}, nil
}

func (s *standIn) DeleteRelationships(ctx context.Context, request *v1.DeleteRelationshipsRequest) (*v1.DeleteRelationshipsResponse, error) {
	var call int
	if err := s.record(ctx, func() { s.deletes = append(s.deletes, request); call = len(s.deletes) }); err != nil {
		return nil, err
	}
	if s.asSubjectErr != nil && request.GetRelationshipFilter().GetOptionalSubjectFilter() != nil {
		return nil, s.asSubjectErr
	}
	return &v1.DeleteRelationshipsResponse{DeletedAt: &v1.ZedToken{Token: fmt.Sprint("deleted-", call)}}, nil
}

func (s *standIn) ImportBulkRelationships(stream v1.PermissionsService_ImportBulkRelationshipsServer) error {
	for {
		request, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if err := s.record(stream.Context(), func() { s.imports = append(s.imports, request) }); err != nil {
			return err
		}
	}
	if s.importErr != nil {
		return s.importErr
	}
	return stream.SendAndClose(&v1.ImportBulkRelationshipsResponse{})
}

func (s *standIn) WriteSchema(ctx context.Context, request *v1.WriteSchemaRequest) (*v1.WriteSchemaResponse, error) {
	if err := s.record(ctx, func() { s.schemas = append(s.schemas, request.Schema) }); err != nil {
		return nil, err
	}
	return &v1.WriteSchemaResponse{}, nil
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return listener
}

func connect(t *testing.T, endpoint, key string) *spicedb.Client {
	t.Helper()
	client, err := spicedb.New(endpoint, key)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return client
}

func serve(t *testing.T, s *standIn) *spicedb.Client {
	t.Helper()
	listener := listen(t)
	server := grpc.NewServer()
	v1.RegisterPermissionsServiceServer(server, s)
	v1.RegisterSchemaServiceServer(server, s)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return connect(t, listener.Addr().String(), key)
}

func refusal(t *testing.T, code codes.Code, reason v1.ErrorReason) error {
	t.Helper()
	refused, err := status.New(code, "refused").WithDetails(&errdetails.ErrorInfo{Reason: reason.String(), Domain: "authzed.com"})
	if err != nil {
		t.Fatalf("build the refusal: %v", err)
	}
	return refused.Err()
}

func evaluation(resource string) access.Evaluation {
	return access.Evaluation{
		Subject:  access.Subject{Type: "group", ID: "eng", Relation: "member"},
		Action:   access.Action{Name: "view"},
		Resource: access.Resource{Type: "document", ID: resource},
	}
}

func subject() *v1.SubjectReference {
	return &v1.SubjectReference{Object: &v1.ObjectReference{ObjectType: "group", ObjectId: "eng"}, OptionalRelation: "member"}
}

var (
	minimizeLatency = &v1.Consistency{Requirement: &v1.Consistency_MinimizeLatency{MinimizeLatency: true}}
	fullyConsistent = &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}}
)

func atLeastAsFresh(token string) *v1.Consistency {
	return &v1.Consistency{Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: &v1.ZedToken{Token: token}}}
}

func atExactSnapshot(token string) *v1.Consistency {
	return &v1.Consistency{Requirement: &v1.Consistency_AtExactSnapshot{AtExactSnapshot: &v1.ZedToken{Token: token}}}
}
