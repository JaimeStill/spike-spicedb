package changes

import (
	"context"
	"fmt"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Tree is the record of the tree in PostgreSQL that a change reads and
// writes.
type Tree interface {
	Directory(ctx context.Context, id string) (blobfs.Directory, error)
	Restrict(ctx context.Context, directoryID string) error
	Unrestrict(ctx context.Context, directoryID string) error
}

// Service runs the changes over a Tree and the access authority's
// relationships.
type Service struct {
	tree          Tree
	relationships *access.Relationships
}

// New returns the Service over tree and relationships, and panics when
// either is nil.
func New(tree Tree, relationships *access.Relationships) *Service {
	if tree == nil {
		panic("changes: New requires a Tree")
	}
	if relationships == nil {
		panic("changes: New requires a Relationships")
	}
	return &Service{tree: tree, relationships: relationships}
}

// Restrict restricts the directory with id, so it uses its own grants alone,
// and returns the token of its relationship write, which access.AtLeast takes.
func (s *Service) Restrict(ctx context.Context, id string) (string, error) {
	link, err := s.accessParent(ctx, id)
	if err != nil {
		return "", fmt.Errorf("changes: restrict %s: %w", id, err)
	}
	token, err := s.write(ctx, access.Delete, link)
	if err != nil {
		return "", fmt.Errorf("changes: restrict %s: remove access_parent: %w", id, err)
	}
	if err := s.tree.Restrict(ctx, id); err != nil {
		return "", fmt.Errorf("changes: restrict %s: %w", id, err)
	}
	return token, nil
}

// Unrestrict lets the directory with id inherit again, and returns the token
// of its relationship write, which access.AtLeast takes.
func (s *Service) Unrestrict(ctx context.Context, id string) (string, error) {
	link, err := s.accessParent(ctx, id)
	if err != nil {
		return "", fmt.Errorf("changes: unrestrict %s: %w", id, err)
	}
	if err := s.tree.Unrestrict(ctx, id); err != nil {
		return "", fmt.Errorf("changes: unrestrict %s: %w", id, err)
	}
	token, err := s.write(ctx, access.Touch, link)
	if err != nil {
		return "", fmt.Errorf("changes: unrestrict %s: add access_parent: %w", id, err)
	}
	return token, nil
}

func (s *Service) write(ctx context.Context, operation access.Operation, relationship access.Relationship) (string, error) {
	return s.relationships.Write(ctx, access.Write{
		Updates: []access.Update{{Operation: operation, Relationship: relationship}},
	})
}

func (s *Service) accessParent(ctx context.Context, id string) (access.Relationship, error) {
	directory, err := s.tree.Directory(ctx, id)
	if err != nil {
		return access.Relationship{}, err
	}
	if directory.ParentID == nil {
		return access.Relationship{}, ErrRoot
	}
	return access.Relationship{
		Resource: access.Resource{Type: "directory", ID: id},
		Relation: "access_parent",
		Subject:  access.Subject{Type: "directory", ID: *directory.ParentID},
	}, nil
}
