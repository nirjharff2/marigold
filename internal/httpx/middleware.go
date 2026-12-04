package httpx

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"marigold/internal/auth"
)

// traceHeader carries the trace id of a request and of its response.
const traceHeader = "X-Request-Id"

// maxTraceIDLen is the greatest length of a trace id a client may choose.
const maxTraceIDLen = 64

// bucketIdle is how long an address makes no request before its bucket is evicted.
const bucketIdle = time.Minute

// wellFormedTraceID reports whether id is 1 to 64 characters of [A-Za-z0-9_-].
func wellFormedTraceID(id string) bool {
	if id == "" || len(id) > maxTraceIDLen {
		return false
	}
	for i := range len(id) {
		c := id[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// response is the writer every layer and handler of the chain writes to. It
// remembers what was sent, for the request log and for the recoverer.
type response struct {
	http.ResponseWriter
	status int   // the status sent; 0 while nothing was written
	bytes  int64 // body bytes written
}

// track returns the response of the chain behind w. Handler wraps the writer of
// the server once; a layer that is given another writer wraps that.
func track(w http.ResponseWriter) *response {
	if rw, ok := w.(*response); ok {
		return rw
	}
	return &response{ResponseWriter: w}
}

func (w *response) WriteHeader(status int) {
	// An informational status precedes the one that counts.
	if w.status == 0 && status >= http.StatusOK {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *response) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

// FlushError flushes the underlying writer, which sends the header when nothing
// was written before. http.ResponseController calls it.
func (w *response) FlushError() error {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap gives http.ResponseController the underlying writer.
func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// recoverer answers a panic of a handler with the 500 problem internal, when
// nothing was written yet, and logs the type of the panic value, never the value.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := track(w)
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			s.log.LogAttrs(r.Context(), slog.LevelError, "http panic",
				slog.String("panic", fmt.Sprintf("%T", v)),
				slog.String("stack", string(debug.Stack())))
			if rw.status == 0 {
				Error(rw, r, http.StatusInternalServerError, "internal", "the server failed to handle the request")
			}
		}()
		next.ServeHTTP(rw, r)
	})
}

// requestLog writes one record per request after its handler returned: method,
// mux pattern, status, body bytes and duration. Nothing a client chose beyond
// the method is in it.
func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := track(w)
		start := time.Now()
		returned := false
		defer func() {
			status := rw.status
			switch {
			case status != 0:
			case returned:
				status = http.StatusOK
			default:
				// The handler panicked before it wrote: the recoverer answers 500.
				status = http.StatusInternalServerError
			}
			// The mux recorded the pattern on r; it is empty when no
			// registered handler ran.
			s.log.LogAttrs(r.Context(), slog.LevelInfo, "http request",
				slog.String("method", r.Method),
				slog.String("pattern", r.Pattern),
				slog.Int("status", status),
				slog.Int64("bytes", rw.bytes),
				slog.Duration("duration", time.Since(start)))
		}()
		next.ServeHTTP(rw, r)
		returned = true
	})
}

// bucket is the token bucket of one client address.
type bucket struct {
	limiter *rate.Limiter
	seen    time.Time // the arrival of the last request of the address
}

// buckets is the rate-limit state of a server: one bucket per client address.
type buckets struct {
	limit rate.Limit
	burst int

	mu     sync.Mutex
	byAddr map[string]*bucket // guarded by mu
	swept  time.Time          // guarded by mu: when idle buckets were last removed
}

func newBuckets(perSecond float64, burst int) *buckets {
	return &buckets{limit: rate.Limit(perSecond), burst: burst, byAddr: make(map[string]*bucket)}
}

// take takes one token of the bucket of addr at now. When there is none it takes
// nothing and returns how long until one is there. A bucket idle for bucketIdle
// is replaced by a full one, and the idle buckets of other addresses are
// removed once per bucketIdle.
func (b *buckets) take(addr string, now time.Time) (ok bool, wait time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Sub(b.swept) >= bucketIdle {
		for key, bk := range b.byAddr {
			if now.Sub(bk.seen) >= bucketIdle {
				delete(b.byAddr, key)
			}
		}
		b.swept = now
	}
	bk := b.byAddr[addr]
	if bk == nil || now.Sub(bk.seen) >= bucketIdle {
		bk = &bucket{limiter: rate.NewLimiter(b.limit, b.burst)}
		b.byAddr[addr] = bk
	}
	bk.seen = now
	if bk.limiter.AllowN(now, 1) {
		return true, 0
	}
	missing := 1 - bk.limiter.TokensAt(now)
	return false, time.Duration(missing / float64(b.limit) * float64(time.Second))
}

// retryAfter returns wait in whole seconds, rounded up and at least 1.
func retryAfter(wait time.Duration) string {
	seconds := math.Ceil(wait.Seconds())
	if !(seconds >= 1) {
		seconds = 1
	}
	return strconv.FormatInt(int64(min(seconds, math.MaxInt32)), 10)
}

// rateLimit lets a request pass when the bucket of its client address has a
// token and answers 429 otherwise. The address is the host of RemoteAddr:
// forwarding headers are a client's word and are ignored.
func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			addr = r.RemoteAddr
		}
		if ok, wait := s.buckets.take(addr, time.Now()); !ok {
			w.Header().Set("Retry-After", retryAfter(wait))
			Error(w, r, http.StatusTooManyRequests, "rate_limited", "too many requests from this address")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// probe records the status and the headers of the mux's own answer to a request
// that no pattern serves, and drops its body.
type probe struct {
	header http.Header
	status int
}

func (p *probe) Header() http.Header { return p.header }

func (p *probe) WriteHeader(status int) {
	if p.status == 0 {
		p.status = status
	}
}

func (p *probe) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}
	return len(b), nil
}

// route is the innermost layer: it caps the body and hands the request to the
// mux. A request that no registered handler serves gets a problem instead of
// the mux's plain text: 405 with the Allow header the mux computed when the
// path matches under other methods, 404 otherwise.
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxBodyBytes)
	}
	fallback, pattern := s.mux.Handler(r)
	if pattern != "" {
		s.mux.ServeHTTP(w, r)
		return
	}
	answer := &probe{header: make(http.Header)}
	fallback.ServeHTTP(answer, r)
	if answer.status == http.StatusMethodNotAllowed {
		if allow := answer.header.Values("Allow"); len(allow) > 0 {
			w.Header()["Allow"] = allow
		}
		Error(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "this route does not answer this method")
		return
	}
	Error(w, r, http.StatusNotFound, "not_found", "no route matches this request")
}

// Authed returns h behind the session check. The token is the session cookie or
// the bearer token of the request. Without a valid session it answers 401 as a
// problem with the code unauthenticated and does not call h; when the
// authenticator fails for another reason it answers 500. With a valid session it
// calls h with a request whose context carries the session (auth.SessionFrom).
func (s *Server) Authed(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refuse := func() {
			w.Header().Set("WWW-Authenticate", "Bearer")
			Error(w, r, http.StatusUnauthorized, "unauthenticated", "a valid session is required")
		}
		token := auth.TokenFromRequest(r)
		if token == "" || s.authn == nil {
			refuse()
			return
		}
		sess, err := s.authn.Authenticate(r.Context(), token)
		switch {
		case errors.Is(err, auth.ErrUnauthenticated):
			refuse()
			return
		case err != nil:
			s.authFailed(r, err)
			Error(w, r, http.StatusInternalServerError, "internal", "the session could not be checked")
			return
		}
		h.ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), sess)))
	})
}

// authFailed logs the failure behind a 500 or a 503 of Authed and of the auth
// routes. err is an error of the auth service: it holds no contact, code or token.
func (s *Server) authFailed(r *http.Request, err error) {
	s.log.LogAttrs(r.Context(), slog.LevelError, "auth request failed", slog.Any("error", err))
}
