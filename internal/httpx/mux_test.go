package httpx_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"marigold/internal/httpx"
)

// panicMarker is the text of the value a handler of these tests panics with.
// No response and no log line may hold it.
const panicMarker = "zz-panic-7f3a"

// allowed returns the methods of an Allow header.
func allowed(h http.Header) []string {
	var out []string
	for _, value := range h.Values("Allow") {
		for method := range strings.SplitSeq(value, ",") {
			if method = strings.TrimSpace(method); method != "" {
				out = append(out, method)
			}
		}
	}
	slices.Sort(out)
	return out
}

// AC-03-2: a request that no pattern matches is answered with the 404
// problem not_found, whose instance names the trace id of the response.
func TestUnknownPathAnswers404AsAProblem(t *testing.T) {
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)
	s.HandleFunc("POST /only-post", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/nope"},
		{http.MethodGet, "/"},
		{http.MethodPost, "/nope"},
		{http.MethodDelete, "/v1/nothing/here"},
		{http.MethodGet, "/healthz/deeper"},
		{http.MethodGet, "/only-post/deeper"},
	} {
		rec := do(t, s, tc.method, tc.target, "")
		p := checkProblem(t, tc.method+" "+tc.target, rec, http.StatusNotFound, "not_found")
		if want := "urn:marigold:trace:" + rec.Header().Get("X-Request-Id"); p.Instance != want {
			t.Errorf("%s %s: instance %q, want %q", tc.method, tc.target, p.Instance, want)
		}
	}
}

// AC-03-2: a path that matches under other methods only is answered with the
// 405 problem method_not_allowed and an Allow header listing those methods,
// for routes added with HandleFunc as for the built-in ones.
func TestWrongMethodAnswers405WithAllow(t *testing.T) {
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)
	called := 0
	s.HandleFunc("POST /only-post", func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusNoContent)
	})
	s.Handle("PUT /both", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	s.Handle("DELETE /both", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	rec := get(t, s, "/only-post")
	checkProblem(t, "GET /only-post", rec, http.StatusMethodNotAllowed, "method_not_allowed")
	if got := allowed(rec.Header()); !slices.Equal(got, []string{"POST"}) {
		t.Errorf("GET /only-post: Allow lists %q, want POST", got)
	}
	if called != 0 {
		t.Errorf("the handler of POST /only-post ran for a GET")
	}

	rec = post(t, s, "/healthz", "")
	checkProblem(t, "POST /healthz", rec, http.StatusMethodNotAllowed, "method_not_allowed")
	if got := allowed(rec.Header()); !slices.Contains(got, "GET") {
		t.Errorf("POST /healthz: Allow lists %q, want it to hold GET", got)
	}

	rec = get(t, s, "/both")
	checkProblem(t, "GET /both", rec, http.StatusMethodNotAllowed, "method_not_allowed")
	if got := allowed(rec.Header()); !slices.Equal(got, []string{"DELETE", "PUT"}) {
		t.Errorf("GET /both: Allow lists %q, want DELETE and PUT", got)
	}

	if rec := post(t, s, "/only-post", ""); rec.Code != http.StatusNoContent || called != 1 {
		t.Errorf("POST /only-post answered %d and ran its handler %d times, want 204 and once", rec.Code, called)
	}
}

// AC-03-2: a response that a registered handler writes itself is never
// replaced, whatever its status: its own 404 and 405 keep their body, their
// content type and their headers.
func TestAHandlersOwnResponseIsNeverReplaced(t *testing.T) {
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusInternalServerError, http.StatusTeapot} {
		s.HandleFunc(fmt.Sprintf("GET /own/%d", status), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Own", "yes")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "my own answer") // the recorder cannot fail
		})
	}
	s.HandleFunc("GET /own/empty-404", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })

	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusInternalServerError, http.StatusTeapot} {
		rec := get(t, s, fmt.Sprintf("/own/%d", status))
		if rec.Code != status || rec.Body.String() != "my own answer" {
			t.Errorf("GET /own/%d answered %d with the body %q, want the handler's own %d and \"my own answer\"", status, rec.Code, rec.Body.String(), status)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Errorf("GET /own/%d has the Content-Type %q, want the handler's text/plain", status, ct)
		}
		if rec.Header().Get("X-Own") != "yes" {
			t.Errorf("GET /own/%d lost a header of the handler", status)
		}
	}
	if rec := get(t, s, "/own/empty-404"); rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
		t.Errorf("a handler's own 404 without a body answered %d with the body %q, want it kept as it is", rec.Code, rec.Body.String())
	}
}

// secretValue is a panic value whose text holds the marker.
type secretValue struct{ note string }

// AC-03-2: a handler that panics before writing is answered with the 500
// problem internal. The panic is logged as "http panic" at ERROR with the
// type of the value and a stack, never the value; the request is logged with
// the status 500; and the server keeps serving.
func TestAPanickingHandlerAnswers500AndTheServerKeepsServing(t *testing.T) {
	values := []any{
		panicMarker,
		errors.New("boom " + panicMarker),
		fmt.Errorf("wrapped: %w", errors.New(panicMarker)),
		secretValue{note: panicMarker},
		&secretValue{note: panicMarker},
		42,
	}
	for _, value := range values {
		t.Run(fmt.Sprintf("%T", value), func(t *testing.T) {
			log, logs := newLogger()
			s := httpx.New(unlimited(httpx.Config{}), log, nil, nil)
			s.HandleFunc("GET /boom", func(w http.ResponseWriter, r *http.Request) { panic(value) })

			rec := get(t, s, "/boom")
			checkProblem(t, "GET /boom", rec, http.StatusInternalServerError, "internal")
			if strings.Contains(rec.Body.String(), panicMarker) {
				t.Errorf("the body of the 500 holds the panic value: %s", rec.Body.String())
			}
			if strings.Contains(logs.String(), panicMarker) {
				t.Errorf("the log holds the panic value:\n%s", logs.String())
			}

			panics := logs.records(t, "http panic")
			if len(panics) != 1 {
				t.Fatalf("the log holds %d records \"http panic\", want 1:\n%s", len(panics), logs.String())
			}
			if panics[0]["level"] != "ERROR" {
				t.Errorf("the record \"http panic\" has the level %v, want ERROR", panics[0]["level"])
			}
			if want := fmt.Sprintf("%T", value); panics[0]["panic"] != want {
				t.Errorf("the record \"http panic\" has panic = %v, want the type of the value, %q", panics[0]["panic"], want)
			}
			if stack, _ := panics[0]["stack"].(string); stack == "" {
				t.Errorf("the record \"http panic\" has no stack: %v", panics[0])
			}
			if panics[0]["trace_id"] != rec.Header().Get("X-Request-Id") {
				t.Errorf("the record \"http panic\" has the trace_id %v, want that of the response, %q", panics[0]["trace_id"], rec.Header().Get("X-Request-Id"))
			}

			requests := logs.requestRecords(t)
			if len(requests) != 1 {
				t.Fatalf("the log holds %d records \"http request\" for one request, want 1", len(requests))
			}
			if got := number(t, requests[0], "status"); got != http.StatusInternalServerError {
				t.Errorf("the request record of a panic has the status %d, want 500", got)
			}
			if requests[0]["pattern"] != "GET /boom" {
				t.Errorf("the request record of a panic has the pattern %v, want \"GET /boom\"", requests[0]["pattern"])
			}

			checkJSON(t, "GET /healthz after a panic", get(t, s, "/healthz"), http.StatusOK, map[string]any{"status": "ok"})
			again := get(t, s, "/boom")
			checkProblem(t, "the second GET /boom", again, http.StatusInternalServerError, "internal")
			if n := len(logs.records(t, "http panic")); n != 2 {
				t.Errorf("the log holds %d records \"http panic\" after two panics, want 2", n)
			}
		})
	}
}

// AC-03-2: a panic behind Authed is recovered like any other.
func TestAPanicBehindAuthedAnswers500(t *testing.T) {
	authn := newStubAuthn()
	s := httpx.New(unlimited(httpx.Config{}), nil, authn, nil)
	s.Handle("GET /boom", s.Authed(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic(panicMarker) })))

	rec := get(t, s, "/boom", header("Authorization", "Bearer "+authn.token))
	checkProblem(t, "GET /boom behind Authed", rec, http.StatusInternalServerError, "internal")
	if strings.Contains(rec.Body.String(), panicMarker) {
		t.Errorf("the body of the 500 holds the panic value: %s", rec.Body.String())
	}
}

// AC-03-3: the body of every request is capped at MaxBodyBytes: a handler
// that reads beyond it gets an error in which errors.As finds a
// *http.MaxBytesError, and one that reads a body of exactly the cap gets it
// whole.
func TestRequestBodiesAreCappedAtMaxBodyBytes(t *testing.T) {
	const limit = 128
	s := httpx.New(unlimited(httpx.Config{MaxBodyBytes: limit}), nil, nil, nil)
	var read int
	var readErr error
	s.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		read, readErr = len(data), err
		w.WriteHeader(http.StatusNoContent)
	})

	post(t, s, "/upload", strings.Repeat("a", limit))
	if readErr != nil || read != limit {
		t.Errorf("a body of exactly MaxBodyBytes was read as %d bytes with the error %v, want %d and nil", read, readErr, limit)
	}

	post(t, s, "/upload", strings.Repeat("a", limit+1))
	var tooBig *http.MaxBytesError
	if !errors.As(readErr, &tooBig) {
		t.Fatalf("reading a body of MaxBodyBytes + 1 returned the error %v, want a *http.MaxBytesError", readErr)
	}
	if tooBig.Limit != limit {
		t.Errorf("the *http.MaxBytesError has the limit %d, want MaxBodyBytes, %d", tooBig.Limit, limit)
	}

	// A handler that reads the oversized body with ReadJSON answers 413,
	// although its own cap is the default of 1 MiB.
	type in struct {
		Name string `json:"name"`
	}
	var jsonErr error
	s.HandleFunc("POST /json", func(w http.ResponseWriter, r *http.Request) {
		if _, jsonErr = httpx.ReadJSON[in](w, r, 0); jsonErr != nil {
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rec := post(t, s, "/json", `{"name":"`+strings.Repeat("a", limit)+`"}`)
	checkProblem(t, "ReadJSON beyond the server-wide cap", rec, http.StatusRequestEntityTooLarge, "body_too_large")
	if !errors.Is(jsonErr, httpx.ErrBodyTooLarge) {
		t.Errorf("ReadJSON beyond the server-wide cap returned %v, want ErrBodyTooLarge", jsonErr)
	}
	if rec := post(t, s, "/json", `{"name":"a"}`); rec.Code != http.StatusNoContent {
		t.Errorf("ReadJSON of a small body behind the server answered %d, want the handler's 204", rec.Code)
	}
}

// AC-03-6: a response writer passed to a handler supports Flush through
// http.NewResponseController when the underlying one does (B35), and the
// handler sees the status and the body it wrote arrive.
func TestHandlersCanFlushThroughTheChain(t *testing.T) {
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)
	var flushErr error
	s.HandleFunc("GET /stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: one\n\n") // the recorder cannot fail
		flushErr = http.NewResponseController(w).Flush()
	})
	rec := get(t, s, "/stream")
	if flushErr != nil {
		t.Errorf("Flush through http.NewResponseController returned %v, want nil: the recorder can flush", flushErr)
	}
	if !rec.Flushed {
		t.Error("the underlying response writer was not flushed")
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "data: one\n\n" {
		t.Errorf("GET /stream answered %d with the body %q, want 200 and the record written", rec.Code, rec.Body.String())
	}
}
