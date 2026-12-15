package tree

// Placement is where a directory is in the tree, and whether it inherits
// access from there.
type Placement struct {
	// ID is the directory's id as PostgreSQL writes it, which can differ in
	// form from the one it was found by.
	ID string

	// ParentID is the directory above it; nil for the root.
	ParentID *string

	// Restricted is whether the directory is recorded as restricted.
	Restricted bool
}
