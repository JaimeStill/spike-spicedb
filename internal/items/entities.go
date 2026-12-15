package items

import (
	"errors"
	"mime"
	"strings"
	"unicode"

	"github.com/standards-lab/blobfs"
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
