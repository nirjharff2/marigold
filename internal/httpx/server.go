// Package httpx is the HTTP edge of Marigold: one ServeMux behind a chain of
// plain middleware, problem documents for errors, strict JSON for bodies, the
// operations routes and the sign-in routes.
package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"marigold/internal/auth"
	"marigold/internal/obs"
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
type Server struct {
	cfg     Config // every field holds its value or its default
	log     *slog.Logger
	authn   Authenticator               // nil: Authed always answers 401
	ready   func(context.Context) error // nil: always ready
	mux     *http.ServeMux              // every route, built-in or added
	origins *http.CrossOriginProtection // with the trusted origins of cfg
	buckets *buckets                    // the rate-limit state of every Handler
	addr    atomic.Pointer[string]      // the bound address; nil before Run has listened
}

// New returns a server with cfg, whose zero fields take their defaults, and the
// routes GET /healthz, GET /readyz, GET /metrics and /debug/pprof/ registered.
// It logs to log (nil discards), resolves sessions with authn (nil: Authed
// always answers 401) and asks ready whether the process can serve (nil:
// always). It performs no I/O and starts no goroutine.
func New(cfg Config, log *slog.Logger, authn Authenticator, ready func(context.Context) error) *Server {
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}
	if cfg.ReadHeaderTimeout <= 0 {
		cfg.ReadHeaderTimeout = 5 * time.Second
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 30 * time.Second
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 120 * time.Second
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = 20 * time.Second
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = defaultMaxBodyBytes
	}
	if cfg.RatePerSecond <= 0 {
		cfg.RatePerSecond = 20
	}
	if cfg.RateBurst <= 0 {
		cfg.RateBurst = 40
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	s := &Server{
		cfg:     cfg,
		log:     log,
		authn:   authn,
		ready:   ready,
		mux:     http.NewServeMux(),
		origins: http.NewCrossOriginProtection(),
		buckets: newBuckets(cfg.RatePerSecond, cfg.RateBurst),
	}
	for _, origin := range cfg.TrustedOrigins {
		// An entry that is not an origin exempts nobody: it is skipped.
		_ = s.origins.AddTrustedOrigin(origin)
	}
	s.origins.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Error(w, r, http.StatusForbidden, "cross_origin", "cross-origin requests that change state are refused")
	}))

	s.mux.HandleFunc("GET /healthz", s.healthz)
	s.mux.HandleFunc("GET /readyz", s.readyz)
	s.mux.Handle("GET /metrics", obs.MetricsHandler())
	obs.RegisterPprof(s.mux)
	return s
}

// Handle registers h for pattern on the server's mux, as http.ServeMux.Handle
// does, panicking as it does for an invalid or conflicting pattern.
func (s *Server) Handle(pattern string, h http.Handler) {
	s.mux.Handle(pattern, h)
}

// HandleFunc is Handle for a function.
func (s *Server) HandleFunc(pattern string, h http.HandlerFunc) {
	s.mux.Handle(pattern, h)
}

// Handler returns the whole chain, outermost first: recoverer, request log,
// rate limit, cross-origin protection, mux. Every response carries X-Request-Id
// and every error is an application/problem+json document: 404 not_found, 405
// method_not_allowed with Allow, 429 rate_limited with Retry-After, 403
// cross_origin, 500 internal after a panic. Every call returns a handler on the
// same mux and the same rate-limit state.
func (s *Server) Handler() http.Handler {
	chain := s.recoverer(s.requestLog(s.rateLimit(s.origins.Handler(http.HandlerFunc(s.route)))))
	// Before anything else the request gets its trace id, and the response
	// carries it whatever happens next.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(traceHeader)
		if !wellFormedTraceID(id) {
			id = obs.NewTraceID()
		}
		w.Header().Set(traceHeader, id)
		chain.ServeHTTP(&response{ResponseWriter: w}, r.WithContext(obs.WithTrace(r.Context(), id)))
	})
}

// Run listens on Config.Addr and serves Handler until ctx ends, then shuts down
// gracefully within ShutdownGrace, letting requests in flight finish. It returns
// nil after a clean shutdown, the listen error when it cannot listen, and an
// error wrapping context.DeadlineExceeded when requests were still running after
// the grace.
func (s *Server) Run(ctx context.Context) error {
	// A context that has ended still gets its listener: the shutdown that
	// follows closes it.
	var lc net.ListenConfig
	ln, err := lc.Listen(context.WithoutCancel(ctx), "tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("httpx: listen: %w", err)
	}
	addr := ln.Addr().String()
	s.addr.Store(&addr)
	s.log.LogAttrs(ctx, slog.LevelInfo, "http server started", slog.String("addr", addr))

	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: s.cfg.ReadHeaderTimeout,
		ReadTimeout:       s.cfg.ReadTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
		// A request keeps the values of ctx and outlives its end: the
		// shutdown lets it finish.
		BaseContext: func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		// Nothing asked the server to stop: the listener failed.
		return fmt.Errorf("httpx: serve: %w", err)
	case <-ctx.Done():
	}

	graceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.ShutdownGrace)
	defer cancel()
	shutdownErr := srv.Shutdown(graceCtx)
	if shutdownErr != nil {
		// Requests outlived the grace. Their connections are closed; that
		// they were running is the error Run reports.
		_ = srv.Close()
	}
	// Serve returned http.ErrServerClosed when the shutdown began.
	<-served
	s.log.LogAttrs(ctx, slog.LevelInfo, "http server stopped")
	if shutdownErr != nil {
		return fmt.Errorf("httpx: shut down: %w", shutdownErr)
	}
	return nil
}

// Addr returns the address the server listens on, as host:port with the real
// port, or "" before Run has bound its listener. It is safe to call while Run
// runs.
func (s *Server) Addr() string {
	if addr := s.addr.Load(); addr != nil {
		return *addr
	}
	return ""
}
