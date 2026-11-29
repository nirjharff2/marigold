package obs_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime/pprof"
	"strings"
	"testing"

	"marigold/internal/obs"
)

// defaultMuxProbes are the requests whose routing on http.DefaultServeMux is
// compared before and after a call of RegisterPprof.
var defaultMuxProbes = []struct{ method, path string }{
	{http.MethodGet, "/debug/pprof/"},
	{http.MethodGet, "/debug/pprof/cmdline"},
	{http.MethodGet, "/debug/pprof/profile"},
	{http.MethodGet, "/debug/pprof/symbol"},
	{http.MethodGet, "/debug/pprof/trace"},
	{http.MethodGet, "/debug/pprof/goroutineleak"},
	{http.MethodGet, "/"},
	{http.MethodGet, "/debug/vars"},
	{http.MethodPost, "/debug/pprof/"},
}

// defaultMuxPatterns returns the pattern that http.DefaultServeMux reports for
// each probe. Only the pattern strings are compared: the handlers are function
// values, and comparing those panics.
func defaultMuxPatterns() []string {
	patterns := make([]string, len(defaultMuxProbes))
	for i, p := range defaultMuxProbes {
		_, patterns[i] = http.DefaultServeMux.Handler(httptest.NewRequest(p.method, p.path, nil))
	}
	return patterns
}

// newPprofMux returns a fresh mux on which RegisterPprof was called. Every
// test obtains its mux here, so every call of RegisterPprof is checked for
// having left http.DefaultServeMux alone.
func newPprofMux(t *testing.T) *http.ServeMux {
	t.Helper()
	before := defaultMuxPatterns()
	mux := http.NewServeMux()
	obs.RegisterPprof(mux)
	for i, after := range defaultMuxPatterns() {
		if after != before[i] {
			p := defaultMuxProbes[i]
			t.Errorf("RegisterPprof changed http.DefaultServeMux: %s %s was routed to the pattern %q and is now routed to %q",
				p.method, p.path, before[i], after)
		}
	}
	return mux
}

// serve sends one request to the mux and returns the recorded response.
func serve(mux *http.ServeMux, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// AC-00-7: the mux that RegisterPprof was given serves the pprof index, an
// HTML page that lists the goroutineleak profile.
func TestRegisterPprofServesTheIndexWithTheGoroutineLeakProfile(t *testing.T) {
	mux := newPprofMux(t)

	rec := serve(mux, http.MethodGet, "/debug/pprof/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /debug/pprof/: status %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("GET /debug/pprof/: Content-Type %q, want %q", got, "text/html; charset=utf-8")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<html") {
		t.Errorf("GET /debug/pprof/: the body is not an HTML page:\n%s", body)
	}
	if !strings.Contains(body, "goroutineleak") {
		t.Errorf("GET /debug/pprof/: the index does not list the goroutineleak profile:\n%s", body)
	}
}

// AC-00-7: the mux serves the goroutineleak profile, as text with debug=1 and
// as gzip-compressed protobuf without.
func TestRegisterPprofServesTheGoroutineLeakProfile(t *testing.T) {
	mux := newPprofMux(t)

	text := serve(mux, http.MethodGet, "/debug/pprof/goroutineleak?debug=1")
	if text.Code != http.StatusOK {
		t.Fatalf("GET /debug/pprof/goroutineleak?debug=1: status %d, want 200\n%s", text.Code, text.Body.String())
	}
	if got := text.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("GET /debug/pprof/goroutineleak?debug=1: Content-Type %q, want %q", got, "text/plain; charset=utf-8")
	}
	if body := text.Body.String(); !strings.HasPrefix(body, "goroutineleak profile: total ") {
		t.Errorf("GET /debug/pprof/goroutineleak?debug=1: the body begins with %.60q, want %q", body, "goroutineleak profile: total ")
	}

	binary := serve(mux, http.MethodGet, "/debug/pprof/goroutineleak")
	if binary.Code != http.StatusOK {
		t.Fatalf("GET /debug/pprof/goroutineleak: status %d, want 200\n%s", binary.Code, binary.Body.String())
	}
	if got := binary.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("GET /debug/pprof/goroutineleak: Content-Type %q, want %q", got, "application/octet-stream")
	}
	if body := binary.Body.Bytes(); !bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
		t.Errorf("GET /debug/pprof/goroutineleak: the body begins with % x, want the gzip header 1f 8b", body[:min(len(body), 8)])
	}
}

// AC-00-7: RegisterPprof registers nothing on http.DefaultServeMux: for every
// probed request the default mux reports the same pattern before and after
// the call, while the mux that was given got its routes.
func TestRegisterPprofRegistersNothingOnTheDefaultMux(t *testing.T) {
	before := defaultMuxPatterns()
	mux := http.NewServeMux()
	obs.RegisterPprof(mux)
	after := defaultMuxPatterns()

	for i, p := range defaultMuxProbes {
		if before[i] != after[i] {
			t.Errorf("http.DefaultServeMux: %s %s was routed to the pattern %q before RegisterPprof and to %q after it",
				p.method, p.path, before[i], after[i])
		}
	}
	if _, pattern := mux.Handler(httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil)); pattern != "GET /debug/pprof/" {
		t.Errorf("the mux given to RegisterPprof routes GET /debug/pprof/ to the pattern %q, want %q", pattern, "GET /debug/pprof/")
	}
}

// AC-00-21: the mux serves every profile of runtime/pprof.Profiles() with
// status 200, as text with debug=1 and as gzip-compressed protobuf without,
// and the index names each of them.
func TestRegisterPprofServesEveryNamedProfile(t *testing.T) {
	mux := newPprofMux(t)
	index := serve(mux, http.MethodGet, "/debug/pprof/").Body.String()

	profiles := pprof.Profiles()
	if len(profiles) == 0 {
		t.Fatal("runtime/pprof.Profiles() is empty")
	}
	for _, p := range profiles {
		t.Run(p.Name(), func(t *testing.T) {
			path := "/debug/pprof/" + url.PathEscape(p.Name())

			text := serve(mux, http.MethodGet, path+"?debug=1")
			if text.Code != http.StatusOK {
				t.Errorf("GET %s?debug=1: status %d, want 200\n%s", path, text.Code, text.Body.String())
			}
			if got := text.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("GET %s?debug=1: Content-Type %q, want %q", path, got, "text/plain; charset=utf-8")
			}

			binary := serve(mux, http.MethodGet, path)
			if binary.Code != http.StatusOK {
				t.Errorf("GET %s: status %d, want 200\n%s", path, binary.Code, binary.Body.String())
			}
			if got := binary.Header().Get("Content-Type"); got != "application/octet-stream" {
				t.Errorf("GET %s: Content-Type %q, want %q", path, got, "application/octet-stream")
			}
			if body := binary.Body.Bytes(); !bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
				t.Errorf("GET %s: the body begins with % x, want the gzip header 1f 8b", path, body[:min(len(body), 8)])
			}

			if !strings.Contains(index, p.Name()) {
				t.Errorf("the index does not name the profile %q", p.Name())
			}
		})
	}
}

// AC-00-21: the mux serves cmdline and symbol with status 200: the command
// line with its arguments separated by NUL bytes, and the symbol table header.
func TestRegisterPprofServesCmdlineAndSymbol(t *testing.T) {
	mux := newPprofMux(t)

	cmdline := serve(mux, http.MethodGet, "/debug/pprof/cmdline")
	if cmdline.Code != http.StatusOK {
		t.Errorf("GET /debug/pprof/cmdline: status %d, want 200", cmdline.Code)
	}
	if got := cmdline.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("GET /debug/pprof/cmdline: Content-Type %q, want %q", got, "text/plain; charset=utf-8")
	}
	if got, want := cmdline.Body.String(), strings.Join(os.Args, "\x00"); got != want {
		t.Errorf("GET /debug/pprof/cmdline: body %q, want the command line %q", got, want)
	}

	symbol := serve(mux, http.MethodGet, "/debug/pprof/symbol")
	if symbol.Code != http.StatusOK {
		t.Errorf("GET /debug/pprof/symbol: status %d, want 200", symbol.Code)
	}
	if got := symbol.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("GET /debug/pprof/symbol: Content-Type %q, want %q", got, "text/plain; charset=utf-8")
	}
	if body := symbol.Body.String(); !strings.HasPrefix(body, "num_symbols: ") {
		t.Errorf("GET /debug/pprof/symbol: the body begins with %.40q, want %q", body, "num_symbols: ")
	}
}

// AC-00-21: the mux routes profile and trace to their own patterns, cmdline
// and symbol to theirs, the index and every other path below it to the index
// pattern, and has no pattern for any other path or method. The profile and
// trace handlers sample for seconds, so they are looked up and not requested.
func TestRegisterPprofRoutesToItsFivePatterns(t *testing.T) {
	mux := newPprofMux(t)
	tests := []struct {
		method  string
		target  string
		pattern string
	}{
		{http.MethodGet, "/debug/pprof/", "GET /debug/pprof/"},
		{http.MethodGet, "/debug/pprof/cmdline", "GET /debug/pprof/cmdline"},
		{http.MethodGet, "/debug/pprof/profile", "GET /debug/pprof/profile"},
		{http.MethodGet, "/debug/pprof/profile?seconds=5", "GET /debug/pprof/profile"},
		{http.MethodGet, "/debug/pprof/symbol", "GET /debug/pprof/symbol"},
		{http.MethodGet, "/debug/pprof/trace", "GET /debug/pprof/trace"},
		{http.MethodGet, "/debug/pprof/trace?seconds=5", "GET /debug/pprof/trace"},
		{http.MethodHead, "/debug/pprof/cmdline", "GET /debug/pprof/cmdline"},
		{http.MethodGet, "/debug/pprof/goroutineleak", "GET /debug/pprof/"},
		{http.MethodGet, "/debug/pprof/heap", "GET /debug/pprof/"},
		{http.MethodGet, "/debug/pprof/no-such-profile", "GET /debug/pprof/"},
		{http.MethodGet, "/debug/pprof/heap/extra", "GET /debug/pprof/"},
		{http.MethodGet, "/", ""},
		{http.MethodGet, "/debug/vars", ""},
		{http.MethodGet, "/debug/", ""},
		{http.MethodGet, "/debug/pprofile", ""},
		{http.MethodGet, "/metrics", ""},
		{http.MethodPost, "/debug/pprof/", ""},
		{http.MethodPost, "/debug/pprof/symbol", ""},
		{http.MethodPost, "/debug/pprof/profile", ""},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			_, pattern := mux.Handler(httptest.NewRequest(tc.method, tc.target, nil))
			if pattern != tc.pattern {
				t.Errorf("%s %s is routed to the pattern %q, want %q", tc.method, tc.target, pattern, tc.pattern)
			}
		})
	}
}

// AC-00-21: a name that is no profile answers 404 with the plain text
// "Unknown profile".
func TestRegisterPprofAnswers404ForAnUnknownProfile(t *testing.T) {
	mux := newPprofMux(t)
	for _, target := range []string{"/debug/pprof/no-such-profile", "/debug/pprof/no-such-profile?debug=1", "/debug/pprof/heap/extra"} {
		t.Run(target, func(t *testing.T) {
			rec := serve(mux, http.MethodGet, target)
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET %s: status %d, want 404", target, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("GET %s: Content-Type %q, want %q", target, got, "text/plain; charset=utf-8")
			}
			if got := strings.TrimSpace(rec.Body.String()); got != "Unknown profile" {
				t.Errorf("GET %s: body %q, want %q", target, got, "Unknown profile")
			}
		})
	}
}

// AC-00-21: a method other than GET and HEAD answers 405 with the header
// "Allow: GET, HEAD" on every pprof path, and HEAD is served like GET.
func TestRegisterPprofAnswers405ForOtherMethods(t *testing.T) {
	mux := newPprofMux(t)
	paths := []string{
		"/debug/pprof/",
		"/debug/pprof/cmdline",
		"/debug/pprof/profile",
		"/debug/pprof/symbol",
		"/debug/pprof/trace",
		"/debug/pprof/heap",
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range paths {
			t.Run(method+" "+path, func(t *testing.T) {
				rec := serve(mux, method, path)
				if rec.Code != http.StatusMethodNotAllowed {
					t.Errorf("%s %s: status %d, want 405", method, path, rec.Code)
				}
				if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
					t.Errorf("%s %s: Allow %q, want %q", method, path, got, "GET, HEAD")
				}
			})
		}
	}

	for _, path := range []string{"/debug/pprof/", "/debug/pprof/cmdline", "/debug/pprof/symbol"} {
		if rec := serve(mux, http.MethodHead, path); rec.Code != http.StatusOK {
			t.Errorf("HEAD %s: status %d, want 200", path, rec.Code)
		}
	}
}

// AC-00-21: the mux has no pattern for "/" or for "/debug/vars": paths
// outside /debug/pprof/ answer 404, and the path without the trailing slash
// gets the redirect of http.ServeMux.
func TestRegisterPprofHasNoPatternOutsideDebugPprof(t *testing.T) {
	mux := newPprofMux(t)
	for _, path := range []string{"/", "/debug/vars", "/debug/", "/metrics", "/healthz", "/debug/pprofile"} {
		if rec := serve(mux, http.MethodGet, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404: RegisterPprof registers the five pprof patterns only", path, rec.Code)
		}
	}

	rec := serve(mux, http.MethodGet, "/debug/pprof")
	if rec.Code != http.StatusTemporaryRedirect {
		t.Errorf("GET /debug/pprof: status %d, want the 307 redirect of http.ServeMux", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/debug/pprof/" {
		t.Errorf("GET /debug/pprof: Location %q, want %q", got, "/debug/pprof/")
	}
}
