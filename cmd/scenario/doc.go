// Command scenario builds a tree of directories and files through blobfs,
// writes its relationships and grants to SpiceDB, and checks who may do what
// with it. It then revokes one grant and repeats that grant's check. It prints
// each check's expected and actual answer, and exits 1 on a mismatch or an
// error. It reads the DATABASE_DSN, SPICEDB_ENDPOINT, and SPICEDB_KEY
// variables, which mise.toml sets; run it through `mise run scenario`.
//
// The package is the process entrypoint and nothing else: main.go derives the
// signal context, makes one call into the composition root, internal/app, and
// exits with the code it returns.
package main
