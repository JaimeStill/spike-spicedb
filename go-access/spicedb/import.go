package spicedb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Imported is the outcome of [Client.Import].
type Imported struct {
	// Token is the provider's token, at least as fresh as every
	// relationship of the import, which access.AtLeast takes.
	Token string

	// Touched reports that SpiceDB already held one of the relationships,
	// so Import touched them all rather than importing them.
	Touched bool
}

// Import writes any number of relationships, naming each once, by
// ImportBulkRelationships, which writes all of them or none. It is native to
// SpiceDB, outside access's standard tier, and a consumer reaches it on the
// Client alone. The bulk import returns no token, so Import touches its last
// relationship again for one. When SpiceDB already holds any of the
// relationships, the bulk import fails whole and Import touches every one
// instead, Limits.MaxUpdates to a write, so a repeat converges; those
// touches are not atomic together. No relationships call nothing and return
// the zero Imported, which has no token.
func (c *Client) Import(ctx context.Context, relationships []access.Relationship) (Imported, error) {
	if len(relationships) == 0 {
		return Imported{}, nil
	}
	err := c.importAll(ctx, relationships)
	touched := status.Code(err) == codes.AlreadyExists
	if err != nil && !touched {
		return Imported{}, fmt.Errorf("spicedb: import %d relationships: %w", len(relationships), err)
	}
	last := relationships[len(relationships)-1:]
	if touched {
		last = relationships
	}
	token, err := c.touchAll(ctx, last)
	if err != nil {
		return Imported{}, fmt.Errorf("spicedb: import %d relationships: %w", len(relationships), err)
	}
	return Imported{Token: token, Touched: touched}, nil
}

func (c *Client) importAll(ctx context.Context, relationships []access.Relationship) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.api.ImportBulkRelationships(ctx)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(relationships, maxUpdates) {
		request := &v1.ImportBulkRelationshipsRequest{Relationships: make([]*v1.Relationship, len(batch))}
		for i, r := range batch {
			request.Relationships[i] = relationship(r)
		}
		err := stream.Send(request)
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

func (c *Client) touchAll(ctx context.Context, relationships []access.Relationship) (string, error) {
	var token string
	for batch := range slices.Chunk(relationships, maxUpdates) {
		write := access.Write{Updates: make([]access.Update, len(batch))}
		for i, r := range batch {
			write.Updates[i] = access.Update{Operation: access.Touch, Relationship: r}
		}
		written, err := c.Write(ctx, write)
		if err != nil {
			return "", err
		}
		token = written
	}
	return token, nil
}
