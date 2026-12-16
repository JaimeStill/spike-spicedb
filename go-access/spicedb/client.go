package spicedb

import (
	"context"
	"errors"
	"fmt"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const (
	maxSearch        = 1_000
	maxRelationships = 1_000
	maxUpdates       = 1_000
	maxPreconditions = 1_000
)

var (
	_ access.Reader             = (*Client)(nil)
	_ access.RelationshipReader = (*Client)(nil)
	_ access.Writer             = (*Client)(nil)
)

// Client is the SpiceDB provider: an access.Reader, an
// access.RelationshipReader, and an access.Writer over one SpiceDB. A Client is
// safe for concurrent use.
type Client struct {
	api *authzed.Client
}

// New builds a Client of the SpiceDB at endpoint, a host and port, which it
// reaches in plaintext with the preshared key. It calls nothing, so it
// succeeds while SpiceDB is down. An empty endpoint or key is an error. The
// caller closes the Client.
func New(endpoint, key string) (*Client, error) {
	if endpoint == "" {
		return nil, errors.New("spicedb: endpoint required")
	}
	if key == "" {
		return nil, errors.New("spicedb: preshared key required")
	}
	api, err := authzed.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(presharedKey(key)),
	)
	if err != nil {
		return nil, fmt.Errorf("spicedb: client: %w", err)
	}
	return &Client{api: api}, nil
}

type presharedKey string

func (k presharedKey) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(k)}, nil
}

func (presharedKey) RequireTransportSecurity() bool { return false }

// Close closes the connection.
func (c *Client) Close() error {
	return c.api.Close()
}

// WriteSchema replaces SpiceDB's schema with text, in SpiceDB's schema
// language. It always writes and never compares first, so writing the same
// text again changes nothing.
func (c *Client) WriteSchema(ctx context.Context, text string) error {
	if _, err := c.api.WriteSchema(ctx, &v1.WriteSchemaRequest{Schema: text}); err != nil {
		return fmt.Errorf("spicedb: write schema: %w", err)
	}
	return nil
}

// Limits returns the defaults of SpiceDB's --max-lookup-resources-limit,
// --max-read-relationships-limit,
// --write-relationships-max-updates-per-call, and
// --update-relationships-max-preconditions-per-call, 1,000 each.
func (c *Client) Limits() access.Limits {
	return access.Limits{
		MaxSearch:        maxSearch,
		MaxRelationships: maxRelationships,
		MaxUpdates:       maxUpdates,
		MaxPreconditions: maxPreconditions,
	}
}

func object(kind, id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: kind, ObjectId: id}
}

func subject(s access.Subject) *v1.SubjectReference {
	return &v1.SubjectReference{Object: object(s.Type, s.ID), OptionalRelation: s.Relation}
}
