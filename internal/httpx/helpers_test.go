package httpx_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"marigold/internal/httpx"
	"marigold/internal/obs"
)

// The content types of the contract.
const (
	problemType = "application/problem+json"
	jsonType    = "application/json; charset=utf-8"
)

// wellFormedID is the form of a trace id the server accepts and generates.
var wellFormedID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// unlimited returns cfg with a rate limit that no test reaches, unless cfg
// sets its own.
func unlimited(cfg httpx.Config) httpx.Config {
	if cfg.RatePerSecond == 0 {
		cfg.RatePerSecond = 1e6
	}
	if cfg.RateBurst == 0 {
		cfg.RateBurst = 1e6
	}
	return cfg
}

// logBuffer is the mutex-guarded buffer behind the logger of a test.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// newLogger returns the logger of the contract, at DEBUG and in JSON, and the
// buffer it writes to.
func newLogger() (*slog.Logger, *logBuffer) {
	buf := &logBuffer{}
	return obs.NewLogger(buf, obs.Options{Level: slog.LevelDebug, Format: "json"}), buf
}

// lines decodes every line of the log as one JSON object.
func (l *logBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.Lines(l.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m, jsontext.AllowDuplicateNames(true)); err != nil {
			t.Fatalf("the log line %q is not a JSON object: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

// records returns the lines of the log with the given msg.
func (l *logBuffer) records(t *testing.T, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range l.lines(t) {
		if line["msg"] == msg {
			out = append(out, line)
		}
	}
	return out
}

// requestRecords returns the "http request" records of the log.
func (l *logBuffer) requestRecords(t *testing.T) []map[string]any {
	t.Helper()
	return l.records(t, "http request")
}

// option changes a request before it is served.
type option func(*http.Request)

// from sets the address of the client.
func from(remoteAddr string) option {
	return func(r *http.Request) { r.RemoteAddr = remoteAddr }
}

// header sets one request header.
func header(name, value string) option {
	return func(r *http.Request) { r.Header[http.CanonicalHeaderKey(name)] = []string{value} }
}

// cookie adds one cookie.
func cookie(name, value string) option {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: name, Value: value}) }
}

// do serves one request through the whole chain of s and returns the
// recorded response. It asserts what holds for every response of Handler: it
// carries a well-formed X-Request-Id.
func do(t *testing.T, s *httpx.Server, method, target, body string, opts ...option) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, target, reader)
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if ids := rec.Header().Values("X-Request-Id"); len(ids) != 1 || !wellFormedID.MatchString(ids[0]) {
		t.Errorf("%s %s: the response has the X-Request-Id headers %q, want exactly one well-formed id", method, target, ids)
	}
	return rec
}

// get serves a GET request.
func get(t *testing.T, s *httpx.Server, target string, opts ...option) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, http.MethodGet, target, "", opts...)
}

// post serves a POST request with a body.
func post(t *testing.T, s *httpx.Server, target, body string, opts ...option) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, http.MethodPost, target, body, opts...)
}

// decodeProblem decodes a recorded response as a problem document and asserts
// its content type, its headers and that the member status equals the status
// sent. Unknown members fail the test.
func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) httpx.Problem {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != problemType {
		t.Errorf("Content-Type = %q, want %q", got, problemType)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control of a problem = %q, want \"no-store\"", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options of a problem = %q, want \"nosniff\"", got)
	}
	var p httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("the body is not a problem document: %v\n%s", err, rec.Body.Bytes())
	}
	if p.Status != rec.Code {
		t.Errorf("the problem has the status %d and the response %d, want them equal", p.Status, rec.Code)
	}
	if p.Type == "" || p.Title == "" {
		t.Errorf("the problem has the type %q and the title %q, want both filled", p.Type, p.Title)
	}
	return p
}

// checkProblem asserts that rec is the problem with that status and code.
func checkProblem(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code string) httpx.Problem {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s: status %d, want %d; body: %s", what, rec.Code, status, rec.Body.Bytes())
	}
	p := decodeProblem(t, rec)
	if p.Code != code {
		t.Errorf("%s: problem code %q, want %q", what, p.Code, code)
	}
	return p
}

// decodeObject decodes a JSON body as an object.
func decodeObject(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("the body is not a JSON object: %v\n%s", err, body)
	}
	return m
}

// checkJSON asserts that rec has that status, the JSON content type of the
// contract and a body that is exactly the object want.
func checkJSON(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, want map[string]any) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s: status %d, want %d; body: %s", what, rec.Code, status, rec.Body.Bytes())
	}
	if got := rec.Header().Get("Content-Type"); got != jsonType {
		t.Errorf("%s: Content-Type = %q, want %q", what, got, jsonType)
	}
	got := decodeObject(t, rec.Body.Bytes())
	if len(got) != len(want) {
		t.Errorf("%s: body %s, want exactly %v", what, rec.Body.Bytes(), want)
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s: member %q = %v, want %v", what, name, got[name], value)
		}
	}
}

// number returns the numeric member name of a log record.
func number(t *testing.T, rec map[string]any, name string) int {
	t.Helper()
	f, ok := rec[name].(float64)
	if !ok {
		t.Fatalf("the record %v has the member %s = %v, want a number", rec, name, rec[name])
	}
	return int(f)
}
