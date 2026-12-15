// Package identity names the caller of each HTTP request. Nothing here
// authenticates anyone: the spike takes the caller's word, in a header meant
// for development alone.
//
//   - Development names the caller from the header, built by NewDevelopment.
//     Its Start logs a warning that callers aren't authenticated, and its
//     Middleware refuses a request that names no caller.
//   - Header is the header's name.
//   - Caller returns the caller the middleware named.
package identity
