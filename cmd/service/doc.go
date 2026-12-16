// Command service serves the tree of directories and files over HTTP: opening
// an item, a directory's page, what is shared with the caller, search,
// creating, renaming, moving, and deleting a directory or a file, restricting
// and unrestricting a directory, who has access and changing it, and groups,
// deleting them included, and their members. It also runs the relay, which applies each recorded change to
// SpiceDB again, and the sweepers, which finish the deletes that requests left.
// It doesn't authenticate its callers, so it starts only where a setting allows
// that, and listens on loopback alone. It exits 1 when its configuration doesn't
// load, when startup fails, or when it doesn't shut down cleanly. It reads the
// variables that internal/settings lists, which mise.toml sets; run it through
// `mise run serve`.
//
// The package is the process entrypoint and nothing else: main.go derives the
// signal context, loads the configuration, makes one call into the composition
// root, internal/service, and exits with the code it returns.
package main
