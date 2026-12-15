package identity

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/standards-lab/go-web-sdk"
)

// Header is the development header that names a request's caller.
const Header = "X-Development-Caller"

var valid = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type callerKey struct{}

// Development names each request's caller from [Header].
type Development struct {
	logger *slog.Logger
	errors *web.ErrorWriter
}

// NewDevelopment returns a Development that logs to logger, and panics when
// it is nil. The caller makes sure that only a development setup builds one.
func NewDevelopment(logger *slog.Logger) *Development {
	if logger == nil {
		panic("identity: NewDevelopment requires a Logger")
	}
	return &Development{logger: logger, errors: web.NewErrorWriter(logger)}
}

// Start logs a warning that callers aren't authenticated.
func (d *Development) Start(ctx context.Context) error {
	d.logger.WarnContext(ctx, "callers are not authenticated: each request names its own", "header", Header)
	return nil
}

// Middleware passes next a request whose context carries its caller. It
// answers 401 unless the request has exactly one [Header], whose value is 1 to
// 128 ASCII letters, digits, hyphens, or underscores.
func (d *Development) Middleware(next http.Handler) http.Handler {
	return web.Handle(func(w http.ResponseWriter, r *http.Request) error {
		values := r.Header.Values(Header)
		if len(values) != 1 || !valid.MatchString(values[0]) {
			w.Header().Set("WWW-Authenticate", Header)
			return web.Problem{
				Status: http.StatusUnauthorized,
				Detail: "name the caller in one " + Header + " header: 1 to 128 letters, digits, hyphens, or underscores",
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, values[0])))
		return nil
	}, d.errors)
}

// Caller returns the caller a middleware of this package named in ctx. It
// panics when there is none, since the route was then mounted outside the
// middleware.
func Caller(ctx context.Context) string {
	caller, ok := ctx.Value(callerKey{}).(string)
	if !ok {
		panic("identity: Caller requires a request behind the Middleware")
	}
	return caller
}
