package changes

import (
	"context"
	"fmt"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	"github.com/JaimeStill/spike-spicedb/internal/access"
)

// Tree is the record of the tree in PostgreSQL that a change reads and
// writes.
type Tree interface {
	Directory(ctx context.Context, id string) (blobfs.Directory, error)
	Restrict(ctx context.Context, directoryID string) error
	Unrestrict(ctx context.Context, directoryID string) error
}

// Authority is the access authority a change writes.
type Authority interface {
	Touch(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error)
	Delete(ctx context.Context, relationships []*v1.Relationship) (*v1.ZedToken, error)
}

// Service runs the changes over a Tree and an Authority.
type Service struct {
	tree      Tree
	authority Authority
}

// New returns the Service over tree and authority, and panics when either is
// nil.
func New(tree Tree, authority Authority) *Service {
	if tree == nil {
		panic("changes: New requires a Tree")
	}
	if authority == nil {
		panic("changes: New requires an Authority")
	}
	return &Service{tree: tree, authority: authority}
}

// Restrict restricts the directory with id, so it uses its own grants alone,
// and returns the token of its SpiceDB write.
func (s *Service) Restrict(ctx context.Context, id string) (*v1.ZedToken, error) {
	link, err := s.accessParent(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("changes: restrict %s: %w", id, err)
	}
	token, err := s.authority.Delete(ctx, []*v1.Relationship{link})
	if err != nil {
		return nil, fmt.Errorf("changes: restrict %s: remove access_parent: %w", id, err)
	}
	if err := s.tree.Restrict(ctx, id); err != nil {
		return nil, fmt.Errorf("changes: restrict %s: %w", id, err)
	}
	return token, nil
}

// Unrestrict lets the directory with id inherit again, and returns the token
// of its SpiceDB write.
func (s *Service) Unrestrict(ctx context.Context, id string) (*v1.ZedToken, error) {
	link, err := s.accessParent(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("changes: unrestrict %s: %w", id, err)
	}
	if err := s.tree.Unrestrict(ctx, id); err != nil {
		return nil, fmt.Errorf("changes: unrestrict %s: %w", id, err)
	}
	token, err := s.authority.Touch(ctx, []*v1.Relationship{link})
	if err != nil {
		return nil, fmt.Errorf("changes: unrestrict %s: add access_parent: %w", id, err)
	}
	return token, nil
}

func (s *Service) accessParent(ctx context.Context, id string) (*v1.Relationship, error) {
	directory, err := s.tree.Directory(ctx, id)
	if err != nil {
		return nil, err
	}
	if directory.ParentID == nil {
		return nil, ErrRoot
	}
	return access.Relate(access.Object("directory", id), "access_parent",
		access.Itself(access.Object("directory", *directory.ParentID))), nil
}
