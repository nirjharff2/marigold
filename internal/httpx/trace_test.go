package httpx_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"marigold/internal/httpx"
	"marigold/internal/obs"
)

// requestRecordMembers are the members a "http request" line may have: the
// five attributes of the contract and what the logger of obs adds itself.
var requestRecordMembers = map[string]bool{
	"time": true, "level": true, "msg": true, "service": true, "version": true, "trace_id": true,
	"method": true, "pattern": true, "status": true, "bytes": true, "duration": true,
}

// checkRequestRecord asserts the fixed record of one request: level INFO,
// the attributes method, pattern, status, bytes and duration, and no other.
func checkRequestRecord(t *testing.T, rec map[string]any, traceID, method, pattern string, status, bytes int) {
	t.Helper()
	if rec["level"] != "INFO" {
		t.Errorf("the request record has the level %v, want INFO", rec["level"])
	}
	if rec["trace_id"] != traceID {
		t.Errorf("the request record has the trace_id %v, want %q", rec["trace_id"], traceID)
	}
	if rec["method"] != method {
		t.Errorf("the request record has the method %v, want %q", rec["method"], method)
	}
	if got, ok := rec["pattern"].(string); !ok || got != pattern {
		t.Errorf("the request record has the pattern %v, want %q", rec["pattern"], pattern)
	}
	if got := number(t, rec, "status"); got != status {
		t.Errorf("the request record has the status %d, want %d", got, status)
	}
	if got := number(t, rec, "bytes"); got != bytes {
		t.Errorf("the request record has bytes = %d, want %d", got, bytes)
	}
	if _, ok := rec["duration"]; !ok {
		t.Errorf("the request record has no member duration: %v", rec)
	}
	for name := range rec {
		if !requestRecordMembers[name] {
			t.Errorf("the request record has the member %q, want no attribute beyond method, pattern, status, bytes and duration: %v", name, rec)
		}
	}
}

// onlyRequestRecord returns the one "http request" record of the log.
func onlyRequestRecord(t *testing.T, logs *logBuffer) map[string]any {
	t.Helper()
	records := logs.requestRecords(t)
	if len(records) != 1 {
		t.Fatalf("the log holds %d records \"http request\" for one request, want 1:\n%s", len(records), logs.String())
	}
	return records[0]
}

// AC-03-6: a well-formed X-Request-Id is echoed in the response, is the
// trace id a handler finds in the context of its request, and appears as
// trace_id in the one "http request" record, next to the method, the mux
// pattern, the status, the number of body bytes and a duration.
func TestAWellFormedRequestIDIsEchoedAndLogged(t *testing.T) {
	ids := []string{"req_42-A", "a", "0", "_", "-", strings.Repeat("x", 64), "018f3a4e-7b1c-7d2e-8f30-123456789abc"}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			log, logs := newLogger()
			s := httpx.New(unlimited(httpx.Config{}), log, nil, nil)
			var seen string
			s.HandleFunc("GET /trace", func(w http.ResponseWriter, r *http.Request) {
				seen = obs.TraceID(r.Context())
				// The header is set before the handler runs.
				_, _ = io.WriteString(w, w.Header().Get("X-Request-Id")) // the recorder cannot fail
			})

			rec := get(t, s, "/healthz", header("X-Request-Id", id))
			if got := rec.Header().Get("X-Request-Id"); got != id {
				t.Errorf("the response has X-Request-Id = %q, want the id of the request, %q", got, id)
			}
			checkRequestRecord(t, onlyRequestRecord(t, logs), id, http.MethodGet, "GET /healthz", http.StatusOK, rec.Body.Len())
			if rec.Body.Len() == 0 {
				t.Error("GET /healthz wrote no body, so the bytes of its record prove nothing")
			}

			rec = get(t, s, "/trace", header("X-Request-Id", id))
			if seen != id {
				t.Errorf("obs.TraceID in the handler = %q, want %q", seen, id)
			}
			if rec.Body.String() != id {
				t.Errorf("the handler saw the response header X-Request-Id = %q, want it set at once to %q", rec.Body.String(), id)
			}
		})
	}
}

// AC-03-6: a missing or malformed X-Request-Id is replaced by a generated
// id: 36 well-formed characters, different for every request, in the
// response header, in the context of the handler and in the request record.
func TestAMissingOrMalformedRequestIDIsReplaced(t *testing.T) {
	tests := []struct {
		name string
		opts []option
		sent string
	}{
		{"missing", nil, ""},
		{"empty", []option{header("X-Request-Id", "")}, ""},
		{"65 characters", []option{header("X-Request-Id", strings.Repeat("x", 65))}, strings.Repeat("x", 65)},
		{"a space", []option{header("X-Request-Id", "has space")}, "has space"},
		{"a slash", []option{header("X-Request-Id", "a/b")}, "a/b"},
		{"a dot", []option{header("X-Request-Id", "a.b")}, "a.b"},
		{"a newline", []option{header("X-Request-Id", "zz-id\n7f3a")}, "zz-id\n7f3a"},
		{"non-ASCII", []option{header("X-Request-Id", "অতিথি")}, "অতিথি"},
		{"a well-formed id with a space at the end", []option{header("X-Request-Id", "req-42 ")}, "req-42 "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			log, logs := newLogger()
			s := httpx.New(unlimited(httpx.Config{}), log, nil, nil)
			var seen []string
			s.HandleFunc("GET /trace", func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, obs.TraceID(r.Context()))
			})

			first := get(t, s, "/trace", tc.opts...).Header().Get("X-Request-Id")
			second := get(t, s, "/trace", tc.opts...).Header().Get("X-Request-Id")
			for _, id := range []string{first, second} {
				if len(id) != 36 || !wellFormedID.MatchString(id) {
					t.Errorf("the generated X-Request-Id is %q, want 36 well-formed characters", id)
				}
				if tc.sent != "" && id == tc.sent {
					t.Errorf("the malformed id %q was echoed", tc.sent)
				}
			}
			if first == second {
				t.Errorf("two requests got the same generated id %q", first)
			}
			if len(seen) != 2 || seen[0] != first || seen[1] != second {
				t.Errorf("the handler saw the trace ids %q, want those of the responses, %q and %q", seen, first, second)
			}
			records := logs.requestRecords(t)
			if len(records) != 2 {
				t.Fatalf("the log holds %d records \"http request\" for two requests, want 2", len(records))
			}
			checkRequestRecord(t, records[0], first, http.MethodGet, "GET /trace", http.StatusOK, 0)
			checkRequestRecord(t, records[1], second, http.MethodGet, "GET /trace", http.StatusOK, 0)
			if tc.sent != "" && strings.Contains(logs.String(), tc.sent) {
				t.Errorf("the log holds the malformed id %q:\n%s", tc.sent, logs.String())
			}
		})
	}
}

// AC-03-6: the request record holds the pattern as registered and never the
// path, the query, a header, the address or the body of the request. Its
// status is 200 when the handler wrote none, and its bytes are the body
// bytes written.
func TestTheRequestRecordHoldsThePatternAndNeverThePath(t *testing.T) {
	log, logs := newLogger()
	s := httpx.New(unlimited(httpx.Config{}), log, nil, nil)
	s.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {})
	s.HandleFunc("POST /items/{id}/notes", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the body is read and not kept
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "12345") // the recorder cannot fail
		_, _ = io.WriteString(w, "678")   // two writes count together
	})

	get(t, s, "/items/zz-path-7f3a?zz-query-7f3a=zz-value-7f3a", header("X-Request-Id", "req-1"),
		header("User-Agent", "zz-agent-7f3a"), header("Referer", "https://zz-referer-7f3a.example/"),
		header("X-Forwarded-For", "203.0.113.77"), from("198.51.100.23:4711"))
	post(t, s, "/items/zz-path-7f3a/notes?zz-query-7f3a", `{"note":"zz-body-7f3a"}`, header("X-Request-Id", "req-2"),
		header("Authorization", "Bearer zz-bearer-7f3a"), cookie("mg_session", "zz-cookie-7f3a"), from("198.51.100.23:4711"))
	get(t, s, "/healthz?zz-query-7f3a", header("X-Request-Id", "req-3"), from("198.51.100.23:4711"))

	records := logs.requestRecords(t)
	if len(records) != 3 {
		t.Fatalf("the log holds %d records \"http request\" for three requests, want 3:\n%s", len(records), logs.String())
	}
	checkRequestRecord(t, records[0], "req-1", http.MethodGet, "GET /items/{id}", http.StatusOK, 0)
	checkRequestRecord(t, records[1], "req-2", http.MethodPost, "POST /items/{id}/notes", http.StatusCreated, 8)
	checkRequestRecord(t, records[2], "req-3", http.MethodGet, "GET /healthz", http.StatusOK, len(`{"status":"ok"}`))

	for _, forbidden := range []string{
		"zz-path-7f3a", "zz-query-7f3a", "zz-value-7f3a", "zz-agent-7f3a", "zz-referer-7f3a", "zz-body-7f3a",
		"zz-bearer-7f3a", "zz-cookie-7f3a", "198.51.100.23", "203.0.113.77",
	} {
		if strings.Contains(logs.String(), forbidden) {
			t.Errorf("the log holds %q, a part of a request:\n%s", forbidden, logs.String())
		}
	}
}

// AC-03-19: a request that no registered handler served is logged with an
// empty pattern and its status: the 429 of the rate limit, the 403 of the
// cross-origin protection, the 404 and the 405 of the mux.
func TestRequestsThatReachNoHandlerAreLoggedWithAnEmptyPattern(t *testing.T) {
	t.Run("429", func(t *testing.T) {
		log, logs := newLogger()
		s := httpx.New(httpx.Config{RatePerSecond: 0.001, RateBurst: 1}, log, nil, nil)
		if rec := get(t, s, "/healthz", header("X-Request-Id", "req-1")); rec.Code != http.StatusOK {
			t.Fatalf("the first request answered %d, want 200", rec.Code)
		}
		rec := get(t, s, "/healthz", header("X-Request-Id", "req-2"))
		checkProblem(t, "the second request of a burst of one", rec, http.StatusTooManyRequests, "rate_limited")
		records := logs.requestRecords(t)
		if len(records) != 2 {
			t.Fatalf("the log holds %d records \"http request\" for two requests, want 2", len(records))
		}
		checkRequestRecord(t, records[0], "req-1", http.MethodGet, "GET /healthz", http.StatusOK, len(`{"status":"ok"}`))
		checkRequestRecord(t, records[1], "req-2", http.MethodGet, "", http.StatusTooManyRequests, rec.Body.Len())
	})

	t.Run("403, 404 and 405", func(t *testing.T) {
		log, logs := newLogger()
		s := httpx.New(unlimited(httpx.Config{}), log, nil, nil)
		s.HandleFunc("POST /only-post", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

		refused := post(t, s, "/only-post", "", header("X-Request-Id", "req-403"), header("Sec-Fetch-Site", "cross-site"))
		checkProblem(t, "a cross-site POST", refused, http.StatusForbidden, "cross_origin")
		missing := get(t, s, "/nope", header("X-Request-Id", "req-404"))
		checkProblem(t, "GET /nope", missing, http.StatusNotFound, "not_found")
		wrong := get(t, s, "/only-post", header("X-Request-Id", "req-405"))
		checkProblem(t, "GET /only-post", wrong, http.StatusMethodNotAllowed, "method_not_allowed")
		served := post(t, s, "/only-post", "", header("X-Request-Id", "req-204"))

		records := logs.requestRecords(t)
		if len(records) != 4 {
			t.Fatalf("the log holds %d records \"http request\" for four requests, want 4:\n%s", len(records), logs.String())
		}
		checkRequestRecord(t, records[0], "req-403", http.MethodPost, "", http.StatusForbidden, refused.Body.Len())
		checkRequestRecord(t, records[1], "req-404", http.MethodGet, "", http.StatusNotFound, missing.Body.Len())
		checkRequestRecord(t, records[2], "req-405", http.MethodGet, "", http.StatusMethodNotAllowed, wrong.Body.Len())
		checkRequestRecord(t, records[3], "req-204", http.MethodPost, "POST /only-post", http.StatusNoContent, served.Body.Len())
	})
}
