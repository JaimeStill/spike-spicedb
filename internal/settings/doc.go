// Package settings reads the programs' configuration from the environment:
//
//   - Load reads and checks what a composition root needs to reach
//     PostgreSQL and SpiceDB, and returns it as Settings.
//   - Settings holds go-database's configuration and SpiceDB's endpoint and
//     key.
//   - LoadService reads and checks the service's whole configuration, and
//     returns it as a Service.
//   - Service is Settings with the server's address and timeouts, the log,
//     the shutdown's bound, and the level limit.
//   - AllowDevelopmentCallers names the variable without which the service
//     refuses to start.
package settings
