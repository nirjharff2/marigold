package httpx_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"marigold/internal/httpx"
)

// echoServer returns a server with POST, PUT, DELETE and GET /echo. calls
// counts the requests that reached a handler.
func echoServer(cfg httpx.Config) (s *httpx.Server, calls *int) {
	s = httpx.New(unlimited(cfg), nil, nil, nil)
	calls = new(int)
	reached := func(w http.ResponseWriter, r *http.Request) {
		*calls++
		w.WriteHeader(http.StatusNoContent)
	}
	s.HandleFunc("POST /echo", reached)
	s.HandleFunc("PUT /echo", reached)
	s.HandleFunc("DELETE /echo", reached)
	s.HandleFunc("GET /echo", reached)
	return s, calls
}

// checkExpectation guards the expectation of a test case: the contract says
// the layer is http.NewCrossOriginProtection with the trusted origins that
// it accepts, so that protection, asked directly, must decide as the test
// expects. A disagreement is an error of the test, not of the server.
func checkExpectation(t *testing.T, trusted []string, refused bool, method, target string, opts ...option) {
	t.Helper()
	protection := http.NewCrossOriginProtection()
	for _, origin := range trusted {
		_ = protection.AddTrustedOrigin(origin) // an entry it rejects is skipped, as the contract says
	}
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	for _, opt := range opts {
		opt(req)
	}
	if got := protection.Check(req) != nil; got != refused {
		t.Fatalf("test error: http.CrossOriginProtection refuses this request: %v, and the test expects: %v", got, refused)
	}
}

// AC-03-5: a cross-site POST is refused with the 403 problem cross_origin
// and does not reach its handler; a same-origin POST, one with neither
// header and one from a trusted origin pass; a GET always passes.
func TestCrossOriginProtection(t *testing.T) {
	const target = "http://marigold.example/echo"
	tests := []struct {
		name    string
		method  string
		opts    []option
		refused bool
	}{
		{"POST from another site", http.MethodPost, []option{header("Sec-Fetch-Site", "cross-site")}, true},
		{"POST from another site of the same registrable domain", http.MethodPost, []option{header("Sec-Fetch-Site", "same-site")}, true},
		{"POST with a foreign Origin and no Sec-Fetch-Site", http.MethodPost, []option{header("Origin", "https://evil.example")}, true},
		{"POST with a foreign Origin and cross-site", http.MethodPost, []option{header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://evil.example")}, true},
		{"POST whose Origin has the host as a prefix", http.MethodPost, []option{header("Origin", "http://marigold.example.evil.example")}, true},
		{"PUT from another site", http.MethodPut, []option{header("Sec-Fetch-Site", "cross-site")}, true},
		{"DELETE from another site", http.MethodDelete, []option{header("Sec-Fetch-Site", "cross-site")}, true},

		{"POST from the same origin", http.MethodPost, []option{header("Sec-Fetch-Site", "same-origin")}, false},
		{"POST started by the user", http.MethodPost, []option{header("Sec-Fetch-Site", "none")}, false},
		{"POST with neither header", http.MethodPost, nil, false},
		{"POST whose Origin is the host", http.MethodPost, []option{header("Origin", "http://marigold.example")}, false},
		{"POST from a trusted origin, cross-site", http.MethodPost, []option{header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://app.example")}, false},
		{"POST from a trusted origin without Sec-Fetch-Site", http.MethodPost, []option{header("Origin", "https://app.example")}, false},
		{"PUT from a trusted origin", http.MethodPut, []option{header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://app.example")}, false},
		{"GET from another site", http.MethodGet, []option{header("Sec-Fetch-Site", "cross-site")}, false},
		{"GET with a foreign Origin", http.MethodGet, []option{header("Origin", "https://evil.example")}, false},
		{"GET from another site with a foreign Origin", http.MethodGet, []option{header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://evil.example")}, false},
	}
	// Every expectation is checked against the standard library first.
	for _, tc := range tests {
		checkExpectation(t, []string{"https://app.example"}, tc.refused, tc.method, target, tc.opts...)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, calls := echoServer(httpx.Config{TrustedOrigins: []string{"https://app.example"}})
			rec := do(t, s, tc.method, target, "", tc.opts...)
			if tc.refused {
				checkProblem(t, tc.name, rec, http.StatusForbidden, "cross_origin")
				if *calls != 0 {
					t.Errorf("a refused request reached its handler")
				}
				return
			}
			if rec.Code != http.StatusNoContent || *calls != 1 {
				t.Errorf("the request answered %d and reached its handler %d times, want 204 and once; body: %s", rec.Code, *calls, rec.Body.Bytes())
			}
		})
	}
}

// AC-03-5: without trusted origins a cross-site POST with the Origin of a
// would-be trusted site is refused: the exemption comes from the
// configuration only.
func TestCrossOriginProtectionTrustsOnlyConfiguredOrigins(t *testing.T) {
	const target = "http://marigold.example/echo"
	checkExpectation(t, nil, true, http.MethodPost, target, header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://app.example"))
	for _, origin := range []string{"http://app.example", "https://app.example:8443", "https://sub.app.example", "https://app.example.evil.example"} {
		checkExpectation(t, []string{"https://app.example"}, true, http.MethodPost, target, header("Sec-Fetch-Site", "cross-site"), header("Origin", origin))
	}
	s, calls := echoServer(httpx.Config{})
	rec := post(t, s, "http://marigold.example/echo", "", header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://app.example"))
	checkProblem(t, "a cross-site POST without trusted origins", rec, http.StatusForbidden, "cross_origin")

	other, _ := echoServer(httpx.Config{TrustedOrigins: []string{"https://app.example"}})
	for _, origin := range []string{"http://app.example", "https://app.example:8443", "https://sub.app.example", "https://app.example.evil.example"} {
		rec := post(t, other, "http://marigold.example/echo", "", header("Sec-Fetch-Site", "cross-site"), header("Origin", origin))
		checkProblem(t, "a cross-site POST from "+origin, rec, http.StatusForbidden, "cross_origin")
	}
	if *calls != 0 {
		t.Error("a refused request reached its handler")
	}
}

// AC-03-5: an entry of TrustedOrigins that is not an origin is skipped: New
// still returns a server, and the valid entries next to it work.
func TestAnInvalidTrustedOriginIsSkipped(t *testing.T) {
	entries := []string{"not an origin", "", "https://app.example/with/a/path", "https://app.example", "://", "https://second.example"}
	if err := http.NewCrossOriginProtection().AddTrustedOrigin("not an origin"); err == nil {
		t.Fatal("test error: http.CrossOriginProtection accepts \"not an origin\" as a trusted origin")
	}
	for origin, refused := range map[string]bool{"https://app.example": false, "https://second.example": false, "https://evil.example": true} {
		checkExpectation(t, entries, refused, http.MethodPost, "http://marigold.example/echo", header("Sec-Fetch-Site", "cross-site"), header("Origin", origin))
	}
	s, calls := echoServer(httpx.Config{TrustedOrigins: entries})

	for _, origin := range []string{"https://app.example", "https://second.example"} {
		rec := post(t, s, "http://marigold.example/echo", "", header("Sec-Fetch-Site", "cross-site"), header("Origin", origin))
		if rec.Code != http.StatusNoContent {
			t.Errorf("a cross-site POST from the trusted origin %s answered %d, want 204: the valid entries still work", origin, rec.Code)
		}
	}
	if *calls != 2 {
		t.Errorf("%d requests reached the handler, want 2", *calls)
	}
	rec := post(t, s, "http://marigold.example/echo", "", header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://evil.example"))
	checkProblem(t, "a cross-site POST from an origin that is not trusted", rec, http.StatusForbidden, "cross_origin")
	if rec := get(t, s, "/healthz"); rec.Code != http.StatusOK {
		t.Errorf("GET /healthz answered %d on a server with invalid trusted origins, want 200", rec.Code)
	}
}
