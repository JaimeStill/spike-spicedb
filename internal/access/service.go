package access

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/JaimeStill/spike-spicedb/schema"
)

// ImportBatch is the most relationships one write carries, the default of
// SpiceDB's --write-relationships-max-updates-per-call, and the most one
// import message carries.
const ImportBatch = 1_000

// LookupBatch is the most resources one Lookup returns, the default of
// SpiceDB's --max-lookup-resources-limit, above which SpiceDB refuses a
// LookupResources limit.
const LookupBatch = 1_000

// Service is a client of SpiceDB. Its methods are safe for concurrent use.
type Service struct {
	client *authzed.Client
}

// New connects to the SpiceDB at endpoint with the preshared key and writes
// the schema. The caller closes the Service.
func New(ctx context.Context, endpoint, key string) (*Service, error) {
	client, err := authzed.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(presharedKey(key)),
	)
	if err != nil {
		return nil, err
	}
	s := &Service{client: client}
	if _, err := client.WriteSchema(ctx, &v1.WriteSchemaRequest{Schema: schema.Text}); err != nil {
		return nil, errors.Join(fmt.Errorf("write the schema: %w", err), s.Close())
	}
	return s, nil
}

type presharedKey string

func (k presharedKey) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(k)}, nil
}

func (presharedKey) RequireTransportSecurity() bool { return false }

// Close closes the connection.
func (s *Service) Close() error {
	return s.client.Close()
}

// Touch writes the relationships, at most ImportBatch, in one atomic write
// that succeeds whether or not each exists.
func (s *Service) Touch(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	return s.write(ctx, v1.RelationshipUpdate_OPERATION_TOUCH, relationships)
}

// Delete removes the relationships, at most ImportBatch, in one atomic
// write; one that is absent is no error.
func (s *Service) Delete(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	return s.write(ctx, v1.RelationshipUpdate_OPERATION_DELETE, relationships)
}

func (s *Service) write(ctx context.Context, operation v1.RelationshipUpdate_Operation, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	updates := make([]*v1.RelationshipUpdate, len(relationships))
	for i, r := range relationships {
		updates[i] = &v1.RelationshipUpdate{Operation: operation, Relationship: r}
	}
	response, err := s.client.WriteRelationships(ctx, &v1.WriteRelationshipsRequest{Updates: updates})
	if err != nil {
		return nil, err
	}
	return response.WrittenAt, nil
}

// Import writes any number of relationships, each once, by bulk import,
// which writes all of them or none. The import returns no token, so Import
// touches its last relationship again for one. When the store already holds
// any of them the import fails whole, and Import touches every relationship
// instead, ImportBatch to a write, so a repeat converges; that fallback is
// not atomic.
func (s *Service) Import(ctx context.Context, relationships []*v1.Relationship) (Imported, error) {
	if len(relationships) == 0 {
		return Imported{}, nil
	}
	err := s.importAll(ctx, relationships)
	if status.Code(err) == codes.AlreadyExists {
		token, err := s.touchAll(ctx, relationships)
		return Imported{Token: token, Touched: true}, err
	}
	if err != nil {
		return Imported{}, fmt.Errorf("import %d relationships: %w", len(relationships), err)
	}
	token, err := s.Touch(ctx, relationships[len(relationships)-1:])
	return Imported{Token: token}, err
}

func (s *Service) importAll(ctx context.Context, relationships []*v1.Relationship) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := s.client.ImportBulkRelationships(ctx)
	if err != nil {
		return err
	}
	for batch := range batches(relationships) {
		err := stream.Send(&v1.ImportBulkRelationshipsRequest{Relationships: batch})
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	_, err = stream.CloseAndRecv()
	return err
}

func (s *Service) touchAll(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error) {
	var token *v1.ZedToken
	for batch := range batches(relationships) {
		written, err := s.Touch(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("touch %d relationships: %w", len(relationships), err)
		}
		token = written
	}
	return token, nil
}

func batches(relationships []*v1.Relationship) iter.Seq[[]*v1.Relationship] {
	return func(yield func([]*v1.Relationship) bool) {
		for start := 0; start < len(relationships); start += ImportBatch {
			if !yield(relationships[start:min(start+ImportBatch, len(relationships))]) {
				return
			}
		}
	}
}

// Allowed reports whether subject has permission on resource, at least as
// fresh as freshness, or with minimize_latency when freshness is nil.
func (s *Service) Allowed(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) (bool, error) {
	response, err := s.client.CheckPermission(ctx, &v1.CheckPermissionRequest{
		Consistency: consistency(freshness),
		Resource:    resource,
		Permission:  permission,
		Subject:     subject,
	})
	if err != nil {
		return false, err
	}
	return response.Permissionship == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION, nil
}

// AllowedAmong answers every check in one request, at least as fresh as
// freshness, or with minimize_latency when freshness is nil, in the order of
// items.
func (s *Service) AllowedAmong(ctx context.Context, freshness *v1.ZedToken, items []*v1.CheckBulkPermissionsRequestItem) ([]bool, error) {
	response, err := s.client.CheckBulkPermissions(ctx, &v1.CheckBulkPermissionsRequest{
		Consistency: consistency(freshness),
		Items:       items,
	})
	if err != nil {
		return nil, err
	}
	if len(response.Pairs) != len(items) {
		return nil, fmt.Errorf("%d answers to %d checks", len(response.Pairs), len(items))
	}
	answers := make(map[string]bool, len(items))
	for _, pair := range response.Pairs {
		if failure := pair.GetError(); failure != nil {
			return nil, status.ErrorProto(failure)
		}
		answers[asked(pair.Request)] = pair.GetItem().GetPermissionship() == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION
	}
	allowed := make([]bool, len(items))
	for i, item := range items {
		answer, ok := answers[asked(item)]
		if !ok {
			return nil, fmt.Errorf("no answer to the check %s", asked(item))
		}
		allowed[i] = answer
	}
	return allowed, nil
}

// Lookup returns the ids of the resources of resourceType on which subject
// has permission, at most page.Limit of them, after page.After, at least as
// fresh as freshness, or with minimize_latency when freshness is nil. It
// refuses a limit above LookupBatch.
func (s *Service) Lookup(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission, resourceType string, page LookupPage) (Found, error) {
	limit := page.Limit
	switch {
	case limit == 0:
		limit = LookupBatch
	case limit < 0 || limit > LookupBatch:
		return Found{}, fmt.Errorf("the lookup limit %d is outside 1 to %d", limit, LookupBatch)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := s.client.LookupResources(ctx, &v1.LookupResourcesRequest{
		Consistency:        consistency(freshness),
		ResourceObjectType: resourceType,
		Permission:         permission,
		Subject:            subject,
		OptionalLimit:      uint32(limit),
		OptionalCursor:     page.After,
	})
	if err != nil {
		return Found{}, err
	}
	var found Found
	var last *v1.Cursor
	returned := 0
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Found{}, err
		}
		returned++
		last = response.AfterResultCursor
		if response.Permissionship == v1.LookupPermissionship_LOOKUP_PERMISSIONSHIP_HAS_PERMISSION {
			found.IDs = append(found.IDs, response.ResourceObjectId)
		}
	}
	if returned == limit {
		found.Next = last
	}
	return found, nil
}

func asked(item *v1.CheckBulkPermissionsRequestItem) string {
	subject := item.Subject
	return fmt.Sprintf("%s:%s#%s@%s:%s#%s",
		item.Resource.ObjectType, item.Resource.ObjectId, item.Permission,
		subject.Object.ObjectType, subject.Object.ObjectId, subject.OptionalRelation)
}

func consistency(token *v1.ZedToken) *v1.Consistency {
	if token == nil {
		return &v1.Consistency{Requirement: &v1.Consistency_MinimizeLatency{MinimizeLatency: true}}
	}
	return &v1.Consistency{Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: token}}
}
