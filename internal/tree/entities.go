package tree

// Placement is where a directory or a file is in the tree, and whether it
// inherits access from there.
type Placement struct {
	// ID is the item's id as PostgreSQL writes it, which can differ in form
	// from the one it was found by.
	ID string

	// ParentID is the directory that holds it; nil for the root.
	ParentID *string

	// Restricted is whether the item is recorded as restricted, which a file
	// never is.
	Restricted bool
}
