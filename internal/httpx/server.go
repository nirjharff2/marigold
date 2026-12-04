// Package httpx is the HTTP edge of Marigold: one ServeMux behind a chain of
// plain middleware, problem documents for errors, strict JSON for bodies, the
// operations routes and the sign-in routes.
package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"marigold/internal/auth"
)

// Config configures a Server. A zero or negative duration or number takes the
// default; an empty Addr is ":8080".
type Config struct {
	Addr              string
	ReadHeaderTimeout time.Duration // default 5s
	ReadTimeout       time.Duration // default 30s
	IdleTimeout       time.Duration // default 120s
	ShutdownGrace     time.Duration // default 20s
	MaxBodyBytes      int64         // default 1 MiB; the cap of every request body
	TrustedOrigins    []string      // origins exempt from cross-origin protection, as "https://host"
	RatePerSecond     float64       // per client address, default 20
	RateBurst         int           // default 40
	SecureCookies     bool          // the Secure attribute of the session cookie
}

// Authenticator resolves a session token. It returns an error that wraps
// auth.ErrUnauthenticated for a token that names no live session.
// *auth.Service implements it.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (auth.Session, error)
}

// Server is the HTTP edge: one ServeMux behind the middleware chain, with the
// operations routes built in. It is safe for concurrent use. Obtain one from New.
type Server struct{}

// New returns a server with cfg, whose zero fields take their defaults, and the
// routes GET /healthz, GET /readyz, GET /metrics and /debug/pprof/ registered.
// It logs to log (nil discards), resolves sessions with authn (nil: Authed
// always answers 401) and asks ready whether the process can serve (nil:
// always). It performs no I/O and starts no goroutine.
func New(cfg Config, log *slog.Logger, authn Authenticator, ready func(context.Context) error) *Server {
	panic("harness:stub phase-03")
}

// Handle registers h for pattern on the server's mux, as http.ServeMux.Handle
// does, panicking as it does for an invalid or conflicting pattern.
func (s *Server) Handle(pattern string, h http.Handler) {
	panic("harness:stub phase-03")
}

// HandleFunc is Handle for a function.
func (s *Server) HandleFunc(pattern string, h http.HandlerFunc) {
	panic("harness:stub phase-03")
}

// Handler returns the whole chain, outermost first: recoverer, request log,
// rate limit, cross-origin protection, mux. Every response carries X-Request-Id
// and every error is an application/problem+json document: 404 not_found, 405
// method_not_allowed with Allow, 429 rate_limited with Retry-After, 403
// cross_origin, 500 internal after a panic. Every call returns a handler on the
// same mux and the same rate-limit state.
func (s *Server) Handler() http.Handler {
	panic("harness:stub phase-03")
}

// Run listens on Config.Addr and serves Handler until ctx ends, then shuts down
// gracefully within ShutdownGrace, letting requests in flight finish. It returns
// nil after a clean shutdown, the listen error when it cannot listen, and an
// error wrapping context.DeadlineExceeded when requests were still running after
// the grace.
func (s *Server) Run(ctx context.Context) error {
	panic("harness:stub phase-03")
}

// Addr returns the address the server listens on, as host:port with the real
// port, or "" before Run has bound its listener. It is safe to call while Run
// runs.
func (s *Server) Addr() string {
	panic("harness:stub phase-03")
}
