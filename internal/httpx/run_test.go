package httpx_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"marigold/internal/httpx"
)

// runBound limits every wait of the tests of Run: they use real sockets on
// the loopback interface and real time.
const runBound = 10 * time.Second

// startRun calls s.Run(ctx) in a goroutine and returns the channel on which
// its result arrives. The goroutine is joined when the test ends.
func startRun(t *testing.T, ctx context.Context, s *httpx.Server) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- s.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		timeout := time.NewTimer(3 * runBound)
		defer timeout.Stop()
		select {
		case <-finished:
		case <-timeout.C:
			t.Errorf("Run did not return within %v of the end of the test", 3*runBound)
		}
	})
	return done
}

// waitAddr reads s.Addr() on a ticker of 5 ms until Run has bound its
// listener. It fails the test when Run returns first or the bound passes.
func waitAddr(t *testing.T, s *httpx.Server, done <-chan error) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), runBound)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if addr := s.Addr(); addr != "" {
			return addr
		}
		select {
		case err := <-done:
			t.Fatalf("Run returned %v before it bound its listener", err)
		case <-ctx.Done():
			t.Fatalf("Addr() stayed empty for %v after Run was called", runBound)
		case <-tick.C:
		}
	}
}

// waitResult waits for the result of Run, at most runBound.
func waitResult(t *testing.T, done <-chan error) error {
	t.Helper()
	timeout := time.NewTimer(runBound)
	defer timeout.Stop()
	select {
	case err := <-done:
		return err
	case <-timeout.C:
		t.Fatalf("Run did not return within %v", runBound)
		return nil
	}
}

// accepts reports whether a TCP connection to addr can be opened.
func accepts(t *testing.T, addr string) bool {
	t.Helper()
	dialer := net.Dialer{Timeout: 500 * time.Millisecond}
	conn, err := dialer.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close() // only the dial matters
	return true
}

// waitClosed dials addr on a ticker until the listener is gone.
func waitClosed(t *testing.T, addr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), runBound)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for accepts(t, addr) {
		select {
		case <-ctx.Done():
			t.Fatalf("the listener on %s still accepted connections %v after the context of Run ended", addr, runBound)
		case <-tick.C:
		}
	}
}

// newClient returns a client of its own that opens one connection per
// request and gives up after runBound.
func newClient(t *testing.T) *http.Client {
	t.Helper()
	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: runBound}
}

// response is what a client goroutine got.
type response struct {
	status int
	header http.Header
	body   string
	err    error
}

// fetch sends one GET request and reads the whole response.
func fetch(ctx context.Context, client *http.Client, url string) response {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return response{err: err}
	}
	resp, err := client.Do(req)
	if err != nil {
		return response{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, header: resp.Header, body: string(body), err: err}
}

// AC-03-7: Run binds its listener, reports the real port through Addr and
// serves the chain. After its context is cancelled the listener closes, a
// request in flight still runs to completion and gets its response, with a
// request context that is not cancelled and keeps the values of the context
// of Run, and Run returns nil within the grace period.
func TestGracefulShutdownLetsARequestInFlightComplete(t *testing.T) {
	const grace = 5 * time.Second
	type ctxKey struct{}
	type observation struct {
		err   error
		value any
	}
	log, logs := newLogger()
	s := httpx.New(unlimited(httpx.Config{Addr: "127.0.0.1:0", ShutdownGrace: grace}), log, nil, nil)
	started, release := make(chan struct{}), make(chan struct{})
	observed := make(chan observation, 1)
	s.HandleFunc("GET /slow", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		observed <- observation{err: r.Context().Err(), value: r.Context().Value(ctxKey{})}
		_, _ = io.WriteString(w, "done") // a failed write shows in the client's result
	})

	if addr := s.Addr(); addr != "" {
		t.Errorf("Addr() = %q before Run, want \"\"", addr)
	}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "zz-value-7f3a"))
	defer cancel()
	done := startRun(t, ctx, s)
	addr := waitAddr(t, s, done)

	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || port == "" || port == "0" {
		t.Fatalf("Addr() = %q after binding, want 127.0.0.1 and the real port", addr)
	}
	if again := s.Addr(); again != addr {
		t.Errorf("Addr() changed from %q to %q while Run runs", addr, again)
	}

	client := newClient(t)
	health := fetch(t.Context(), client, "http://"+addr+"/healthz")
	if health.err != nil || health.status != http.StatusOK || health.header.Get("X-Request-Id") == "" {
		t.Fatalf("GET /healthz on the address of Run: status %d, X-Request-Id %q, error %v; want 200 through the chain",
			health.status, health.header.Get("X-Request-Id"), health.err)
	}

	result := make(chan response, 1)
	go func() { result <- fetch(t.Context(), client, "http://"+addr+"/slow") }()
	select {
	case <-started:
	case <-time.After(runBound):
		t.Fatalf("the request did not reach its handler within %v", runBound)
	}

	cancelled := time.Now()
	cancel()
	waitClosed(t, addr)
	select {
	case err := <-done:
		t.Fatalf("Run returned %v while a request was in flight, want it to wait for the request", err)
	default:
	}

	close(release)
	var got response
	select {
	case got = <-result:
	case <-time.After(runBound):
		t.Fatalf("the client got no response within %v of the release of the handler", runBound)
	}
	if got.err != nil || got.status != http.StatusOK || got.body != "done" {
		t.Errorf("the request in flight got the status %d, the body %q and the error %v, want 200 and \"done\"", got.status, got.body, got.err)
	}
	seen := <-observed
	if seen.err != nil {
		t.Errorf("the context of the request in flight had the error %v after the context of Run ended, want it not cancelled", seen.err)
	}
	if seen.value != "zz-value-7f3a" {
		t.Errorf("the context of the request holds the value %v, want that of the context of Run", seen.value)
	}

	if err := waitResult(t, done); err != nil {
		t.Errorf("Run returned %v after a graceful shutdown, want nil", err)
	}
	if elapsed := time.Since(cancelled); elapsed >= grace {
		t.Errorf("Run returned %v after its context ended, want well within the grace of %v", elapsed, grace)
	}
	if accepts(t, addr) {
		t.Errorf("the address %s still accepts connections after Run returned", addr)
	}

	startedAt, stoppedAt, requestAt := -1, -1, -1
	for i, line := range logs.lines(t) {
		switch line["msg"] {
		case "http server started":
			if startedAt >= 0 {
				t.Error("the log holds two records \"http server started\", want one")
			}
			startedAt = i
			if line["level"] != "INFO" || line["addr"] != addr {
				t.Errorf("the record \"http server started\" is %v, want level INFO and addr %q", line, addr)
			}
		case "http server stopped":
			if stoppedAt >= 0 {
				t.Error("the log holds two records \"http server stopped\", want one")
			}
			stoppedAt = i
			if line["level"] != "INFO" {
				t.Errorf("the record \"http server stopped\" has the level %v, want INFO", line["level"])
			}
		case "http request":
			if line["pattern"] == "GET /slow" {
				requestAt = i
			}
		}
	}
	if startedAt < 0 || stoppedAt < 0 || requestAt < 0 {
		t.Fatalf("the log lacks \"http server started\", \"http server stopped\" or the record of the request in flight:\n%s", logs.String())
	}
	if !(startedAt < requestAt && requestAt < stoppedAt) {
		t.Errorf("the records are in the order started %d, request in flight %d, stopped %d; want that order ascending", startedAt, requestAt, stoppedAt)
	}
}

// AC-03-7: Run with a context that had ended before the call shuts down at
// once and returns nil, never http.ErrServerClosed.
func TestGracefulShutdownOfAContextThatHadEnded(t *testing.T) {
	s := httpx.New(unlimited(httpx.Config{Addr: "127.0.0.1:0", ShutdownGrace: 5 * time.Second}), nil, nil, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := startRun(t, ctx, s)
	if err := waitResult(t, done); err != nil {
		t.Errorf("Run with a cancelled context returned %v, want nil", err)
	}
}

// AC-03-7: without a request in flight Run returns nil promptly after its
// context ends, and it served concurrent requests until then.
func TestGracefulShutdownAfterConcurrentRequests(t *testing.T) {
	const clients = 16
	log, logs := newLogger()
	s := httpx.New(unlimited(httpx.Config{Addr: "127.0.0.1:0", ShutdownGrace: 5 * time.Second}), log, nil, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startRun(t, ctx, s)
	addr := waitAddr(t, s, done)

	client := newClient(t)
	results := make([]response, clients)
	var wg sync.WaitGroup
	for i := range clients {
		wg.Go(func() { results[i] = fetch(t.Context(), client, "http://"+addr+"/healthz") })
	}
	wg.Wait()
	ids := map[string]bool{}
	for i, r := range results {
		if r.err != nil || r.status != http.StatusOK {
			t.Errorf("concurrent request %d: status %d, error %v; want 200", i, r.status, r.err)
		}
		ids[r.header.Get("X-Request-Id")] = true
	}
	if len(ids) != clients {
		t.Errorf("%d concurrent requests got %d different X-Request-Id values, want one each", clients, len(ids))
	}

	cancelled := time.Now()
	cancel()
	if err := waitResult(t, done); err != nil {
		t.Errorf("Run returned %v after its context ended, want nil", err)
	}
	if elapsed := time.Since(cancelled); elapsed >= 5*time.Second {
		t.Errorf("Run without a request in flight returned %v after its context ended, want well within the grace", elapsed)
	}
	if n := len(logs.requestRecords(t)); n != clients {
		t.Errorf("the log holds %d records \"http request\" for %d requests, want one each", n, clients)
	}
}

// AC-03-19: when a request is still running at the end of the grace, Run
// closes its connection and returns an error wrapping
// context.DeadlineExceeded.
func TestRunReturnsDeadlineExceededWhenARequestOutlivesTheGrace(t *testing.T) {
	const grace = 100 * time.Millisecond
	s := httpx.New(unlimited(httpx.Config{Addr: "127.0.0.1:0", ShutdownGrace: grace}), nil, nil, nil)
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release) // lets the handler end with the test
	s.HandleFunc("GET /stuck", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startRun(t, ctx, s)
	addr := waitAddr(t, s, done)

	client := newClient(t)
	result := make(chan response, 1)
	go func() { result <- fetch(t.Context(), client, "http://"+addr+"/stuck") }()
	select {
	case <-started:
	case <-time.After(runBound):
		t.Fatalf("the request did not reach its handler within %v", runBound)
	}

	cancelled := time.Now()
	cancel()
	err := waitResult(t, done)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run returned %v with a request that outlives the grace, want an error wrapping context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(cancelled); elapsed < grace-10*time.Millisecond {
		t.Errorf("Run returned %v after its context ended, want it to wait for the grace of %v", elapsed, grace)
	}

	// The connection of the request is closed: the client gets no response.
	select {
	case got := <-result:
		if got.err == nil {
			t.Errorf("the client of the stuck request got the status %d, want an error: its connection is closed", got.status)
		}
	case <-time.After(runBound):
		t.Errorf("the client of the stuck request was still waiting %v after Run returned, want its connection closed", runBound)
	}
}

// AC-03-19: when the address is taken, Run returns the listen error, in
// which errors.As finds a *net.OpError, and Addr stays empty.
func TestRunReturnsTheListenErrorWhenTheAddressIsTaken(t *testing.T) {
	var lc net.ListenConfig
	held, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("hold a loopback port: %v", err)
	}
	defer held.Close()

	log, logs := newLogger()
	s := httpx.New(unlimited(httpx.Config{Addr: held.Addr().String(), ShutdownGrace: time.Second}), log, nil, nil)
	done := startRun(t, t.Context(), s)
	err = waitResult(t, done)
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		t.Fatalf("Run on an address that is taken returned %v, want an error in which errors.As finds a *net.OpError", err)
	}
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run on an address that is taken returned %v, want the listen error only", err)
	}
	if addr := s.Addr(); addr != "" {
		t.Errorf("Addr() = %q after a failed listen, want \"\"", addr)
	}
	if n := len(logs.records(t, "http server started")); n != 0 {
		t.Errorf("the log holds %d records \"http server started\" although Run could not listen", n)
	}
}
