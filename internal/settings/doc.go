// Package settings reads what a composition root needs to reach PostgreSQL
// and SpiceDB from the environment:
//
//   - Load reads and checks every setting, and returns them as Settings.
//   - Settings holds go-database's configuration and SpiceDB's endpoint and
//     key.
package settings
