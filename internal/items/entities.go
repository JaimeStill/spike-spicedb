package items

import (
	"errors"
	"mime"
	"strings"
	"unicode"
	"uuid"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

// Directory is a directory's record.
type Directory struct {
	ID string `json:"id"`

	// ParentID is the directory above it; nil for the root.
	ParentID *string `json:"parent_id"`

	Name string `json:"name"`

	// Version advances when the directory is moved, renamed, or marked for
	// deletion. Restricting it leaves the version as it is.
	Version int64 `json:"version"`

	// Restricted is whether the directory uses its own grants alone.
	Restricted bool `json:"restricted"`
}

// File is a file's record.
type File struct {
	ID string `json:"id"`

	// ParentID is the directory that holds it.
	ParentID string `json:"parent_id"`

	Name string `json:"name"`

	// Version advances when the file is moved, renamed, or marked for
	// deletion.
	Version int64 `json:"version"`

	// Type is the media type its creator declared.
	Type string `json:"type"`

	// Size is its contents' length in bytes.
	Size int64 `json:"size"`
}

// CreateDirectory is what creating a directory takes.
type CreateDirectory struct {
	Name string `json:"name"`
}

// Validate refuses a name that blobfs refuses. A refusal is an
// [InvalidError].
func (c CreateDirectory) Validate() error {
	return validateName(c.Name)
}

// CreateFile is what creating a file takes. A file is created with no
// contents, so its creator declares its type.
type CreateFile struct {
	Name string `json:"name"`

	// Type is the file's media type, such as text/markdown.
	Type string `json:"type"`
}

// Validate refuses a name that blobfs refuses, and a type that is missing or
// isn't a media type. A refusal is an [InvalidError].
func (c CreateFile) Validate() error {
	if err := validateName(c.Name); err != nil {
		return err
	}
	return validateType(c.Type)
}

// Rename is what renaming a directory or a file takes.
type Rename struct {
	Name string `json:"name"`
}

// Validate refuses a name that blobfs refuses. A refusal is an
// [InvalidError].
func (r Rename) Validate() error {
	return validateName(r.Name)
}

// Move is what moving a directory or a file takes. The item keeps its name.
type Move struct {
	// ParentID is the directory it moves into.
	ParentID string `json:"parent_id"`
}

// Holder names a user or a group: one that a grant is made to, or a member.
type Holder struct {
	// Kind is user or group.
	Kind string `json:"kind"`

	ID string `json:"id"`
}

// Validate refuses a kind that is neither user nor group, and an id that isn't
// a sharing.ValidHolderID. A refusal is an [InvalidError].
func (h Holder) Validate() error {
	return h.validate("holder")
}

func (h Holder) validate(field string) error {
	if h.Kind != userKind && h.Kind != groupKind {
		return &InvalidError{Field: field + ".kind", Reason: "must be user or group"}
	}
	if !sharing.ValidHolderID(h.ID) {
		return &InvalidError{Field: field + ".id", Reason: "must be 1 to 1,024 ASCII letters, digits, and the characters / _ | - = +"}
	}
	return nil
}

func (h Holder) validateGroup(field string) error {
	if id, err := uuid.Parse(h.ID); h.Kind == groupKind && (err != nil || id.String() != h.ID) {
		return &InvalidError{Field: field + ".id", Reason: "must be a group's id, a UUID in lower case"}
	}
	return nil
}

func (h Holder) subject() access.Subject {
	if h.Kind == groupKind {
		return sharing.Group(h.ID)
	}
	return sharing.User(h.ID)
}

// Grant is what granting access to a directory or a file takes.
type Grant struct {
	Holder Holder `json:"holder"`

	// Role is the one role the holder has on the item from now on.
	Role sharing.Role `json:"role"`
}

// Validate refuses a holder as [Holder.Validate] does, a group whose id isn't a
// UUID as the service writes one, in lower case, and a role that isn't one. A
// refusal is an [InvalidError].
func (g Grant) Validate() error {
	if err := g.Holder.Validate(); err != nil {
		return err
	}
	if err := g.Holder.validateGroup("holder"); err != nil {
		return err
	}
	if !g.Role.Valid() {
		return &InvalidError{Field: "role", Reason: "must be viewer, editor, or owner"}
	}
	return nil
}

// Revoke is what revoking access to a directory or a file takes. It names no
// role, because a holder has at most one on an item.
type Revoke struct {
	Holder Holder `json:"holder"`
}

// Validate refuses a holder as [Holder.Validate] does.
func (r Revoke) Validate() error {
	return r.Holder.Validate()
}

// NameGroup is what creating a group takes, and what renaming one does.
type NameGroup struct {
	// Name is one that no other group has.
	Name string `json:"name"`
}

// Validate refuses a name as groups.ValidateName does. A refusal is an
// [InvalidError].
func (n NameGroup) Validate() error {
	err := groups.ValidateName(n.Name)
	if refused, ok := errors.AsType[*groups.NameError](err); ok {
		return &InvalidError{Field: "name", Reason: refused.Reason}
	}
	return err
}

// AddMember is what adding a member to a group takes.
type AddMember struct {
	// Member is a user, or a group whose members are members too.
	Member Holder `json:"member"`
}

// Validate refuses a member as [Grant.Validate] refuses a holder.
func (a AddMember) Validate() error {
	if err := a.Member.validate("member"); err != nil {
		return err
	}
	return a.Member.validateGroup("member")
}

// RemoveMember is what removing a member from a group takes.
type RemoveMember struct {
	Member Holder `json:"member"`
}

// Validate refuses a member as [Holder.Validate] refuses a holder. A group's id
// needn't be a UUID, because an imported one's may not be.
func (r RemoveMember) Validate() error {
	return r.Member.validate("member")
}

func (m Move) destination() (access.Resource, error) {
	id, err := uuid.Parse(m.ParentID)
	if err != nil {
		return access.Resource{}, &InvalidError{Field: "parent_id", Reason: "must be a UUID"}
	}
	return access.Resource{Type: directoryType, ID: id.String()}, nil
}

func validateName(name string) error {
	err := blobfs.ValidateName(blobfs.NormalizeName(name))
	if refused, ok := errors.AsType[*blobfs.NameError](err); ok {
		return &InvalidError{Field: "name", Reason: refused.Reason}
	}
	return err
}

func validateType(declared string) error {
	if declared == "" {
		return &InvalidError{Field: "type", Reason: "must not be empty"}
	}
	parsed, _, err := mime.ParseMediaType(declared)
	if err != nil || !strings.Contains(parsed, "/") || strings.ContainsFunc(declared, unicode.IsControl) {
		return &InvalidError{Field: "type", Reason: "must be a media type, such as text/markdown"}
	}
	return nil
}
