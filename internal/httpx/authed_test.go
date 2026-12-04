package httpx_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"marigold/internal/auth"
	"marigold/internal/httpx"
)

// stubAuthn is an Authenticator that knows one token. For any other token it
// returns an error that wraps auth.ErrUnauthenticated, unless fail is set:
// then it fails with that error for every token.
type stubAuthn struct {
	token string
	sess  auth.Session
	fail  error

	mu   sync.Mutex
	seen []string
}

func newStubAuthn() *stubAuthn {
	return &stubAuthn{
		token: uuid.NewV7().String() + ".AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8",
		sess:  auth.Session{UserID: uuid.NewV7(), ExpiresAt: time.Date(2027, 1, 31, 12, 0, 0, 0, time.UTC)},
	}
}

func (a *stubAuthn) Authenticate(_ context.Context, token string) (auth.Session, error) {
	a.mu.Lock()
	a.seen = append(a.seen, token)
	a.mu.Unlock()
	if a.fail != nil {
		return auth.Session{}, a.fail
	}
	if token != a.token {
		return auth.Session{}, fmt.Errorf("stub: no session for this token: %w", auth.ErrUnauthenticated)
	}
	return a.sess, nil
}

func (a *stubAuthn) tokens() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.seen...)
}

// meServer returns a server with GET /me behind Authed. The handler writes
// the user id and the expiry of the session it finds in the context of its
// request; calls counts how often it ran.
func meServer(t *testing.T, cfg httpx.Config, authn httpx.Authenticator) (s *httpx.Server, logs *logBuffer, calls *int) {
	t.Helper()
	log, logs := newLogger()
	s = httpx.New(unlimited(cfg), log, authn, nil)
	calls = new(int)
	s.Handle("GET /me", s.Authed(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		sess, ok := auth.SessionFrom(r.Context())
		if !ok {
			http.Error(w, "the context carries no session", http.StatusTeapot)
			return
		}
		_, _ = io.WriteString(w, sess.UserID.String()+" "+sess.ExpiresAt.UTC().Format(time.RFC3339)) // the recorder cannot fail
	})))
	return s, logs, calls
}

// AC-03-11: without a valid session Authed answers 401 as the problem
// unauthenticated with WWW-Authenticate: Bearer and does not call the
// handler: for no token, an unknown token, and a nil authenticator.
func TestAuthedAnswers401WithoutAValidSession(t *testing.T) {
	authn := newStubAuthn()
	unknown := uuid.NewV7().String() + ".HxwdHBsaGRgXFhUUExIREA8ODQwLCgkIBwYFBAMCAQA"
	tests := []struct {
		name  string
		authn httpx.Authenticator
		opts  []option
	}{
		{"no token", authn, nil},
		{"an unknown token in the cookie", authn, []option{cookie(auth.CookieName, unknown)}},
		{"an unknown token in the header", authn, []option{header("Authorization", "Bearer "+unknown)}},
		{"an empty cookie", authn, []option{cookie(auth.CookieName, "")}},
		{"the token under another scheme", authn, []option{header("Authorization", "Basic "+authn.token)}},
		{"the token without a scheme", authn, []option{header("Authorization", authn.token)}},
		{"the token in a cookie of another name", authn, []option{cookie("session", authn.token)}},
		{"the token in the query", authn, nil},
		{"a nil authenticator and no token", nil, nil},
		{"a nil authenticator and a token in the cookie", nil, []option{cookie(auth.CookieName, authn.token)}},
		{"a nil authenticator and a token in the header", nil, []option{header("Authorization", "Bearer "+authn.token)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, _, calls := meServer(t, httpx.Config{}, tc.authn)
			target := "/me"
			if tc.name == "the token in the query" {
				target = "/me?token=" + authn.token + "&mg_session=" + authn.token
			}
			rec := get(t, s, target, tc.opts...)
			checkProblem(t, "GET /me", rec, http.StatusUnauthorized, "unauthenticated")
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("WWW-Authenticate = %q, want \"Bearer\"", got)
			}
			if *calls != 0 {
				t.Errorf("the handler behind Authed ran %d times without a valid session, want never", *calls)
			}
			if len(rec.Header().Values("Set-Cookie")) != 0 {
				t.Errorf("the 401 of Authed sets a cookie: %q", rec.Header().Values("Set-Cookie"))
			}
		})
	}
}

// AC-03-11: with a valid session cookie or bearer token Authed calls the
// handler with a request whose context carries the session. The cookie wins
// over the header.
func TestAuthedPassesTheSessionToTheHandler(t *testing.T) {
	authn := newStubAuthn()
	unknown := uuid.NewV7().String() + ".HxwdHBsaGRgXFhUUExIREA8ODQwLCgkIBwYFBAMCAQA"
	want := authn.sess.UserID.String() + " " + authn.sess.ExpiresAt.Format(time.RFC3339)
	tests := []struct {
		name string
		opts []option
	}{
		{"the session cookie", []option{cookie(auth.CookieName, authn.token)}},
		{"the bearer token", []option{header("Authorization", "Bearer "+authn.token)}},
		{"the bearer token with the scheme in lower case", []option{header("Authorization", "bearer "+authn.token)}},
		{"the bearer token with the scheme in upper case", []option{header("Authorization", "BEARER "+authn.token)}},
		{"a valid cookie and an invalid header", []option{cookie(auth.CookieName, authn.token), header("Authorization", "Bearer "+unknown)}},
		{"an empty cookie and a valid header", []option{cookie(auth.CookieName, ""), header("Authorization", "Bearer "+authn.token)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, _, calls := meServer(t, httpx.Config{}, authn)
			rec := get(t, s, "/me", tc.opts...)
			if rec.Code != http.StatusOK || rec.Body.String() != want {
				t.Fatalf("GET /me answered %d with the body %q, want 200 and the session of the token, %q", rec.Code, rec.Body.String(), want)
			}
			if *calls != 1 {
				t.Errorf("the handler behind Authed ran %d times, want once", *calls)
			}
		})
	}

	t.Run("an invalid cookie and a valid header: the cookie wins", func(t *testing.T) {
		s, _, calls := meServer(t, httpx.Config{}, authn)
		rec := get(t, s, "/me", cookie(auth.CookieName, unknown), header("Authorization", "Bearer "+authn.token))
		checkProblem(t, "GET /me", rec, http.StatusUnauthorized, "unauthenticated")
		if *calls != 0 {
			t.Error("the handler ran although the cookie, which wins over the header, names no session")
		}
	})

	t.Run("the authenticator is asked for the token of the request", func(t *testing.T) {
		seen := newStubAuthn()
		s, _, _ := meServer(t, httpx.Config{}, seen)
		get(t, s, "/me", cookie(auth.CookieName, seen.token))
		get(t, s, "/me", header("Authorization", "Bearer "+unknown))
		got := seen.tokens()
		if len(got) != 2 || got[0] != seen.token || got[1] != unknown {
			t.Errorf("the authenticator was asked %d times, want once with the cookie's token and once with the header's", len(got))
		}
	})

	t.Run("a handler outside Authed has no session", func(t *testing.T) {
		s := httpx.New(unlimited(httpx.Config{}), nil, authn, nil)
		found := true
		s.HandleFunc("GET /open", func(w http.ResponseWriter, r *http.Request) {
			_, found = auth.SessionFrom(r.Context())
		})
		if rec := get(t, s, "/open", cookie(auth.CookieName, authn.token)); rec.Code != http.StatusOK {
			t.Errorf("GET /open answered %d, want 200: it is not behind Authed", rec.Code)
		}
		if found {
			t.Error("a handler that is not behind Authed found a session in its context")
		}
	})
}

// AC-03-20: when the authenticator fails for another reason than
// ErrUnauthenticated, Authed answers 500 as the problem internal, does not
// call the handler, logs "auth request failed" at ERROR and sends no part of
// the error.
func TestAuthedAnswers500WhenTheAuthenticatorFails(t *testing.T) {
	const marker = "zz-authn-7f3a"
	authn := newStubAuthn()
	authn.fail = errors.New("db down " + marker)
	s, logs, calls := meServer(t, httpx.Config{}, authn)

	rec := get(t, s, "/me", cookie(auth.CookieName, authn.token))
	checkProblem(t, "GET /me with a failing authenticator", rec, http.StatusInternalServerError, "internal")
	if *calls != 0 {
		t.Errorf("the handler behind Authed ran %d times although the authenticator failed", *calls)
	}
	if strings.Contains(rec.Body.String(), marker) || strings.Contains(rec.Body.String(), "db down") {
		t.Errorf("the body of the 500 holds the text of the authenticator's error: %s", rec.Body.String())
	}
	if got := rec.Header().Get("WWW-Authenticate"); got != "" {
		t.Errorf("the 500 has WWW-Authenticate = %q, want none: the session was not refused", got)
	}
	failed := logs.records(t, "auth request failed")
	if len(failed) != 1 {
		t.Fatalf("the log holds %d records \"auth request failed\", want 1:\n%s", len(failed), logs.String())
	}
	if failed[0]["level"] != "ERROR" {
		t.Errorf("the record \"auth request failed\" has the level %v, want ERROR", failed[0]["level"])
	}
	if _, ok := failed[0]["error"]; !ok {
		t.Errorf("the record \"auth request failed\" has no member error: %v", failed[0])
	}
	if strings.Contains(logs.String(), authn.token) {
		t.Errorf("the log holds the token of the request:\n%s", logs.String())
	}

	// A refusal is not a failure: it is a 401 and logs no such record.
	authn.fail = fmt.Errorf("lookup: %w", auth.ErrUnauthenticated)
	rec = get(t, s, "/me", cookie(auth.CookieName, authn.token))
	checkProblem(t, "GET /me with a refusing authenticator", rec, http.StatusUnauthorized, "unauthenticated")
	if n := len(logs.records(t, "auth request failed")); n != 1 {
		t.Errorf("the log holds %d records \"auth request failed\" after a refusal, want still 1", n)
	}
}
