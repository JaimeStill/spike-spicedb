package items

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
