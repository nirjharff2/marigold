package httpx_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"marigold/internal/httpx"
)

// checkRateLimited asserts the 429 problem rate_limited with a Retry-After
// of whole seconds, at least 1, and returns that number.
func checkRateLimited(t *testing.T, what string, rec *httptest.ResponseRecorder) int {
	t.Helper()
	checkProblem(t, what, rec, http.StatusTooManyRequests, "rate_limited")
	text := rec.Header().Get("Retry-After")
	seconds, err := strconv.Atoi(text)
	if err != nil || seconds < 1 || strconv.Itoa(seconds) != text {
		t.Errorf("%s: Retry-After = %q, want an integer of at least 1", what, text)
	}
	return seconds
}

// checkPassed asserts that a request reached GET /healthz.
func checkPassed(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Errorf("%s: status %d, want 200; body: %s", what, rec.Code, rec.Body.Bytes())
	}
}

// AC-03-4: with one token per second and a burst of three, the fourth
// request of a client address is answered with the 429 problem rate_limited
// and Retry-After, while another address is unaffected. A refused request
// takes no token: one second later exactly one more request passes. The
// address is the host of RemoteAddr: two ports of one host share a bucket,
// and forwarding headers are ignored.
func TestRateLimitRefusesAClientBeyondItsBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := httpx.New(httpx.Config{RatePerSecond: 1, RateBurst: 3}, nil, nil, nil)
		reached := 0
		s.HandleFunc("GET /count", func(w http.ResponseWriter, r *http.Request) { reached++ })
		const client, other = "192.0.2.1:1234", "192.0.2.2:1234"

		for i := range 3 {
			checkPassed(t, "request "+strconv.Itoa(i+1)+" of a burst of three", get(t, s, "/healthz", from(client)))
		}
		refused := get(t, s, "/healthz", from(client))
		checkRateLimited(t, "the fourth request", refused)
		checkRateLimited(t, "the fifth request", get(t, s, "/healthz", from(client)))

		// A refused request reaches neither the mux nor a handler.
		checkRateLimited(t, "a request for a handler", get(t, s, "/count", from(client)))
		checkRateLimited(t, "a request for no route", get(t, s, "/nope", from(client)))
		if reached != 0 {
			t.Errorf("a rate-limited request reached its handler")
		}

		// Forwarding headers do not change the address.
		checkRateLimited(t, "a request that names another address in forwarding headers", get(t, s, "/healthz", from(client),
			header("X-Forwarded-For", "192.0.2.99"), header("X-Real-Ip", "192.0.2.99"), header("Forwarded", "for=192.0.2.99")))
		// Another port of the same host is the same client.
		checkRateLimited(t, "a request from another port of the host", get(t, s, "/healthz", from("192.0.2.1:4321")))

		// Another address has its own, full bucket at the same instant.
		for i := range 3 {
			checkPassed(t, "request "+strconv.Itoa(i+1)+" of another address", get(t, s, "/healthz", from(other)))
		}
		checkRateLimited(t, "the fourth request of the other address", get(t, s, "/healthz", from(other)))

		// One second refills one token, and the refused requests took none.
		time.Sleep(time.Second)
		checkPassed(t, "a request one second later", get(t, s, "/healthz", from(client)))
		checkRateLimited(t, "the request after it", get(t, s, "/healthz", from("192.0.2.1:4321")))

		time.Sleep(2 * time.Second)
		checkPassed(t, "the first request two seconds later", get(t, s, "/healthz", from(client)))
		checkPassed(t, "the second request two seconds later", get(t, s, "/healthz", from("192.0.2.1:9")))
		checkRateLimited(t, "the third request two seconds later", get(t, s, "/healthz", from(client)))
	})
}

// AC-03-4: a RemoteAddr that does not split into host and port is the
// address as a whole, and an IPv6 host is one address whatever its port.
func TestRateLimitKeysOnTheHostOfRemoteAddr(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := httpx.New(httpx.Config{RatePerSecond: 1, RateBurst: 2}, nil, nil, nil)

		checkPassed(t, "the first request of an address without a port", get(t, s, "/healthz", from("pipe")))
		checkPassed(t, "the second request of an address without a port", get(t, s, "/healthz", from("pipe")))
		checkRateLimited(t, "the third request of an address without a port", get(t, s, "/healthz", from("pipe")))
		checkPassed(t, "a request of another address without a port", get(t, s, "/healthz", from("pipe2")))

		checkPassed(t, "the first request of an IPv6 host", get(t, s, "/healthz", from("[2001:db8::1]:1000")))
		checkPassed(t, "the second request of an IPv6 host", get(t, s, "/healthz", from("[2001:db8::1]:2000")))
		checkRateLimited(t, "the third request of an IPv6 host", get(t, s, "/healthz", from("[2001:db8::1]:3000")))
		checkPassed(t, "a request of another IPv6 host", get(t, s, "/healthz", from("[2001:db8::2]:1000")))
	})
}

// AC-03-4: every request counts, the built-in routes and the requests that
// end in an error included; and every Handler() of a server shares one
// rate-limit state.
func TestRateLimitCountsEveryRequestOnOneState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := httpx.New(httpx.Config{RatePerSecond: 1, RateBurst: 4}, nil, nil, nil)
		s.HandleFunc("POST /only-post", func(w http.ResponseWriter, r *http.Request) {})
		serve := func(h http.Handler, method, target string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
			req.RemoteAddr = "192.0.2.7:1"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}

		first, second := s.Handler(), s.Handler()
		if rec := serve(first, http.MethodGet, "/readyz"); rec.Code != http.StatusOK {
			t.Errorf("GET /readyz answered %d, want 200", rec.Code)
		}
		if rec := serve(second, http.MethodGet, "/nope"); rec.Code != http.StatusNotFound {
			t.Errorf("GET /nope answered %d, want 404", rec.Code)
		}
		if rec := serve(first, http.MethodGet, "/only-post"); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET /only-post answered %d, want 405", rec.Code)
		}
		if rec := serve(second, http.MethodGet, "/healthz"); rec.Code != http.StatusOK {
			t.Errorf("GET /healthz answered %d, want 200", rec.Code)
		}
		checkRateLimited(t, "the fifth request through the first handler", serve(first, http.MethodGet, "/healthz"))
		checkRateLimited(t, "the sixth request through the second handler", serve(second, http.MethodGet, "/healthz"))
		checkRateLimited(t, "the seventh request through a third handler", serve(s.Handler(), http.MethodGet, "/healthz"))
	})
}

// AC-03-4: the defaults are 20 tokens per second and a burst of 40.
func TestRateLimitDefaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := httpx.New(httpx.Config{}, nil, nil, nil)
		for i := range 40 {
			if rec := get(t, s, "/healthz"); rec.Code != http.StatusOK {
				t.Fatalf("request %d of the default burst answered %d, want 200", i+1, rec.Code)
			}
		}
		checkRateLimited(t, "request 41 of the default burst", get(t, s, "/healthz"))

		time.Sleep(time.Second)
		for i := range 20 {
			if rec := get(t, s, "/healthz"); rec.Code != http.StatusOK {
				t.Fatalf("request %d one second later answered %d, want 200: the default rate is 20 per second", i+1, rec.Code)
			}
		}
		checkRateLimited(t, "request 21 one second later", get(t, s, "/healthz"))
	})
}

// AC-03-19: a bucket whose address made no request for a minute is evicted:
// its next request starts a new, full bucket, although the rate alone would
// not have refilled a single token.
func TestRateLimitEvictsABucketIdleForAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := httpx.New(httpx.Config{RatePerSecond: 0.001, RateBurst: 2}, nil, nil, nil)
		const client, busy = "192.0.2.1:1234", "192.0.2.2:1234"

		checkPassed(t, "the first request", get(t, s, "/healthz", from(client)))
		checkPassed(t, "the second request", get(t, s, "/healthz", from(client)))
		checkRateLimited(t, "the third request", get(t, s, "/healthz", from(client)))
		checkPassed(t, "the first request of a second address", get(t, s, "/healthz", from(busy)))

		// Thirty seconds are not a minute: the second address spends its
		// second token on the bucket it had.
		time.Sleep(30 * time.Second)
		checkPassed(t, "the second request of a second address, after 30 seconds", get(t, s, "/healthz", from(busy)))
		checkRateLimited(t, "the third request of a second address", get(t, s, "/healthz", from(busy)))

		// The first address is idle for 61 seconds, the second for 31.
		time.Sleep(31 * time.Second)
		checkPassed(t, "the first request after 61 idle seconds", get(t, s, "/healthz", from(client)))
		checkPassed(t, "the second request after 61 idle seconds", get(t, s, "/healthz", from(client)))
		checkRateLimited(t, "the third request after 61 idle seconds", get(t, s, "/healthz", from(client)))
		checkRateLimited(t, "a request of the address that was idle for 31 seconds only", get(t, s, "/healthz", from(busy)))
	})
}
