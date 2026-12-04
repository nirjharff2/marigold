package httpx_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"marigold/internal/httpx"
	"marigold/internal/obs"
)

// readyMarker is a text that the error of a failing readiness check holds and
// no response may hold.
const readyMarker = "zz-ready-7f3a"

// readiness is a ready function backed by an atomic error that counts its
// calls.
type readiness struct {
	err   atomic.Pointer[error]
	calls atomic.Int32
}

func (r *readiness) fail(err error) { r.err.Store(&err) }

func (r *readiness) recover() { r.err.Store(nil) }

func (r *readiness) check(context.Context) error {
	r.calls.Add(1)
	if p := r.err.Load(); p != nil {
		return *p
	}
	return nil
}

// AC-03-1: GET /healthz answers 200 with the JSON {"status":"ok"} whatever
// ready says, and never calls ready.
func TestHealthzAnswers200WhateverReadySays(t *testing.T) {
	ready := &readiness{}
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, ready.check)

	checkJSON(t, "GET /healthz while ready succeeds", get(t, s, "/healthz"), http.StatusOK, map[string]any{"status": "ok"})
	ready.fail(errors.New("database down " + readyMarker))
	checkJSON(t, "GET /healthz while ready fails", get(t, s, "/healthz"), http.StatusOK, map[string]any{"status": "ok"})
	if n := ready.calls.Load(); n != 0 {
		t.Errorf("GET /healthz called ready %d times, want never", n)
	}

	nilReady := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)
	checkJSON(t, "GET /healthz with a nil ready", get(t, nilReady, "/healthz"), http.StatusOK, map[string]any{"status": "ok"})
}

// AC-03-1: GET /readyz answers 503 as application/problem+json with the code
// not_ready while ready fails, with no part of the error text in the body,
// and 200 with {"status":"ready"} once ready succeeds. It calls ready once
// per request and logs a failure as "readiness check failed" at WARN.
func TestReadyzFollowsReady(t *testing.T) {
	log, logs := newLogger()
	ready := &readiness{}
	s := httpx.New(unlimited(httpx.Config{}), log, nil, ready.check)

	checkJSON(t, "GET /readyz while ready succeeds", get(t, s, "/readyz"), http.StatusOK, map[string]any{"status": "ready"})
	if n := ready.calls.Load(); n != 1 {
		t.Errorf("one GET /readyz called ready %d times, want once", n)
	}
	if n := len(logs.records(t, "readiness check failed")); n != 0 {
		t.Errorf("the log holds %d records \"readiness check failed\" while ready succeeds, want none", n)
	}

	ready.fail(errors.New("database down " + readyMarker))
	for i := range 2 {
		rec := get(t, s, "/readyz")
		p := checkProblem(t, "GET /readyz while ready fails", rec, http.StatusServiceUnavailable, "not_ready")
		if p.Status != http.StatusServiceUnavailable {
			t.Errorf("the problem has the status %d, want 503", p.Status)
		}
		if strings.Contains(rec.Body.String(), readyMarker) || strings.Contains(rec.Body.String(), "database down") {
			t.Errorf("the body of the 503 holds the text of the readiness error: %s", rec.Body.String())
		}
		for name, values := range rec.Header() {
			if strings.Contains(strings.Join(values, " "), readyMarker) {
				t.Errorf("the header %s of the 503 holds the text of the readiness error", name)
			}
		}
		if n := ready.calls.Load(); int(n) != i+2 {
			t.Errorf("ready was called %d times after %d requests, want once per request", n, i+2)
		}
	}
	failed := logs.records(t, "readiness check failed")
	if len(failed) != 2 {
		t.Fatalf("the log holds %d records \"readiness check failed\" after two failing checks, want 2:\n%s", len(failed), logs.String())
	}
	for _, rec := range failed {
		if rec["level"] != "WARN" {
			t.Errorf("the record \"readiness check failed\" has the level %v, want WARN", rec["level"])
		}
		if _, ok := rec["error"]; !ok {
			t.Errorf("the record \"readiness check failed\" has no member error: %v", rec)
		}
	}
	if !strings.Contains(logs.String(), readyMarker) {
		t.Errorf("the log lacks the text of the readiness error, want it logged:\n%s", logs.String())
	}

	ready.recover()
	checkJSON(t, "GET /readyz after ready recovered", get(t, s, "/readyz"), http.StatusOK, map[string]any{"status": "ready"})
}

// AC-03-1: with a nil ready GET /readyz always answers 200.
func TestReadyzWithANilReadyAnswers200(t *testing.T) {
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)
	for range 3 {
		checkJSON(t, "GET /readyz with a nil ready", get(t, s, "/readyz"), http.StatusOK, map[string]any{"status": "ready"})
	}
}

// AC-03-1: ready gets a context derived from the request's, with a timeout
// of two seconds: a ready that blocks until its context ends is answered
// with 503 not_ready after exactly two seconds.
func TestReadyzGivesUpAfterTwoSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log, logs := newLogger()
		// The server may call ready on a goroutine of its own, so what ready
		// sees travels through a channel.
		type observation struct {
			hasDeadline bool
			remaining   time.Duration
			traceID     string
		}
		seen := make(chan observation, 1)
		ready := func(ctx context.Context) error {
			o := observation{traceID: obs.TraceID(ctx)}
			if deadline, ok := ctx.Deadline(); ok {
				o.hasDeadline, o.remaining = true, time.Until(deadline)
			}
			seen <- o
			<-ctx.Done()
			return ctx.Err()
		}
		s := httpx.New(unlimited(httpx.Config{}), log, nil, ready)

		start := time.Now()
		rec := get(t, s, "/readyz", header("X-Request-Id", "ready-42"))
		elapsed := time.Since(start)

		checkProblem(t, "GET /readyz with a ready that blocks", rec, http.StatusServiceUnavailable, "not_ready")
		if elapsed != 2*time.Second {
			t.Errorf("GET /readyz with a ready that blocks answered after %v, want after 2s", elapsed)
		}
		var o observation
		select {
		case o = <-seen:
		default:
			t.Fatal("GET /readyz did not call ready")
		}
		if !o.hasDeadline || o.remaining != 2*time.Second {
			t.Errorf("the context of ready has a deadline: %v, %v from the call; want one 2s from the call", o.hasDeadline, o.remaining)
		}
		if o.traceID != "ready-42" {
			t.Errorf("the context of ready carries the trace id %q, want that of the request: it is derived from the request's", o.traceID)
		}
		if n := len(logs.records(t, "readiness check failed")); n != 1 {
			t.Errorf("the log holds %d records \"readiness check failed\", want 1", n)
		}

		// A ready that answers in time is not cut short.
		slow := httpx.New(unlimited(httpx.Config{}), nil, nil, func(ctx context.Context) error {
			select {
			case <-time.After(1900 * time.Millisecond):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		checkJSON(t, "GET /readyz with a ready that takes 1.9s", get(t, slow, "/readyz"), http.StatusOK, map[string]any{"status": "ready"})
	})
}

// AC-03-1: GET /metrics answers 200 with the expvar document as JSON, and
// the pprof handlers are mounted: GET /debug/pprof/ answers 200, and its own
// 404 for an unknown profile is not a problem document.
func TestMetricsAndPprofAreMounted(t *testing.T) {
	const name = "httpx_test_requests_7f3a"
	obs.NewCounter(name).Add(3)
	s := httpx.New(unlimited(httpx.Config{}), nil, nil, nil)

	rec := get(t, s, "/metrics")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics answered %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != jsonType {
		t.Errorf("GET /metrics has the Content-Type %q, want %q", got, jsonType)
	}
	doc := decodeObject(t, rec.Body.Bytes())
	if got, ok := doc[name].(float64); !ok || got < 3 {
		t.Errorf("the document of GET /metrics has %s = %v, want the published counter", name, doc[name])
	}

	if rec := get(t, s, "/debug/pprof/"); rec.Code != http.StatusOK {
		t.Errorf("GET /debug/pprof/ answered %d, want 200", rec.Code)
	}
	if rec := get(t, s, "/debug/pprof/goroutine?debug=1"); rec.Code != http.StatusOK {
		t.Errorf("GET /debug/pprof/goroutine answered %d, want 200", rec.Code)
	}
	unknown := get(t, s, "/debug/pprof/zz-no-such-profile")
	if unknown.Code != http.StatusNotFound {
		t.Errorf("GET /debug/pprof/zz-no-such-profile answered %d, want pprof's own 404", unknown.Code)
	}
	if ct := unknown.Header().Get("Content-Type"); strings.HasPrefix(ct, problemType) {
		t.Errorf("pprof's own 404 has the Content-Type %q, want its text/plain kept", ct)
	}
}
