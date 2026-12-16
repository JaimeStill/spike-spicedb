// Command scenario builds a tree of directories and files through blobfs,
// records its groups and which are nested, writes its relationships and grants
// to SpiceDB, and checks who may do what with it. It prints a matrix of each
// user's permissions, then each check's expected and actual answer. Last, it
// revokes one grant and repeats that grant's check. It exits 1 on a mismatch or
// an error. It reads the variables that internal/settings lists, which
// mise.toml sets; run it through `mise run scenario`.
//
// The package is the process entrypoint and nothing else: main.go derives the
// signal context, makes one call into the composition root, internal/app, and
// exits with the code it returns.
package main
