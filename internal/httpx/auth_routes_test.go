package httpx_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"marigold/internal/auth"
	"marigold/internal/auth/otp"
	"marigold/internal/httpx"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// authEpoch is the instant of the clock of the auth service in these tests.
var authEpoch = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

// Invented contacts, raw as a person types them and in their canonical form.
const (
	rawEmail   = " Guest-7F3A@Example.com "
	email      = "guest-7f3a@example.com"
	rawPhone   = "+880 1700-000000"
	phone      = "+8801700000000"
	codeRoute  = "/v1/auth/code"
	verifyPath = "/v1/auth/verify"
	logoutPath = "/v1/auth/logout"
)

var tokenForm = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.[A-Za-z0-9_-]{43}$`)

// errSend is the error of a failing sender. Its text holds a marker that no
// response may hold.
var errSend = errors.New("httpx_test: the gateway refused zz-send-7f3a")

// failingSender is a Sender that never delivers.
type failingSender struct{}

func (failingSender) Send(context.Context, string, string) error { return errSend }

// site is a server with the auth routes on a real auth.Service, and GET /me
// behind Authed.
type site struct {
	db   *sql.DB
	rec  *otp.Recorder
	now  atomic.Pointer[time.Time]
	svc  *auth.Service
	s    *httpx.Server
	logs *logBuffer
}

func (x *site) setClock(at time.Time) { x.now.Store(&at) }

// newSite builds a site on storetest.DB(t). A nil sender is a Recorder; pool
// replaces the pool of the auth service when it is not nil.
func newSite(t *testing.T, cfg httpx.Config, acfg auth.Config, sender otp.Sender, pool func(*sql.DB) *sql.DB) *site {
	t.Helper()
	x := &site{db: storetest.DB(t), rec: otp.NewRecorder()}
	x.setClock(authEpoch)
	acfg.Now = func() time.Time { return *x.now.Load() }
	if sender == nil {
		sender = x.rec
	}
	db := x.db
	if pool != nil {
		db = pool(x.db)
	}
	x.svc = auth.New(db, sender, acfg)
	log, logs := newLogger()
	x.logs = logs
	x.s = httpx.New(unlimited(cfg), log, x.svc, nil)
	httpx.RegisterAuth(x.s, x.svc)
	x.s.Handle("GET /me", x.s.Authed(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, _ := auth.SessionFrom(r.Context())
		_, _ = io.WriteString(w, sess.UserID.String()) // the recorder cannot fail
	})))
	return x
}

// closedPool returns a pool on the private schema of db that is closed
// already: every query of the auth service on it fails.
func closedPool(t *testing.T) func(*sql.DB) *sql.DB {
	return func(db *sql.DB) *sql.DB {
		t.Helper()
		var schema string
		if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
			t.Fatalf("read the current schema: %v", err)
		}
		pool, err := store.Open(t.Context(), storetest.DSN(t), store.Options{SearchPath: schema + ",public"})
		if err != nil {
			t.Fatalf("store.Open on the private schema: %v", err)
		}
		if err := pool.Close(); err != nil {
			t.Fatalf("close the second pool: %v", err)
		}
		return pool
	}
}

// requestCode posts a code request for raw and returns the code the recorder
// holds for the canonical contact.
func (x *site) requestCode(t *testing.T, raw, canonical string) string {
	t.Helper()
	rec := post(t, x.s, codeRoute, `{"contact":"`+raw+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST %s answered %d, want 202; body: %s", codeRoute, rec.Code, rec.Body.Bytes())
	}
	code, ok := x.rec.Last(canonical)
	if !ok || code == "" {
		t.Fatal("the recorder holds no code for the canonical contact after a 202")
	}
	return code
}

// signIn requests and verifies a code and returns the session cookie.
func (x *site) signIn(t *testing.T, raw, canonical string) *http.Cookie {
	t.Helper()
	code := x.requestCode(t, raw, canonical)
	rec := post(t, x.s, verifyPath, `{"contact":"`+raw+`","code":"`+code+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s with the delivered code answered %d, want 200; body: %s", verifyPath, rec.Code, rec.Body.Bytes())
	}
	return sessionCookie(t, rec)
}

// sessionCookie parses the one Set-Cookie header of rec.
func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	lines := rec.Header().Values("Set-Cookie")
	if len(lines) != 1 {
		t.Fatalf("the response has %d Set-Cookie headers, want exactly one", len(lines))
	}
	c, err := http.ParseSetCookie(lines[0])
	if err != nil {
		t.Fatalf("the Set-Cookie header does not parse: %v", err)
	}
	if c.Name != auth.CookieName {
		t.Fatalf("the cookie is named %q, want %q", c.Name, auth.CookieName)
	}
	return c
}

// checkNoStore asserts the Cache-Control of every response of an auth route.
func checkNoStore(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s: Cache-Control = %q, want \"no-store\"", what, got)
	}
}

// checkNoCookie asserts that a response sets no cookie.
func checkNoCookie(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Errorf("%s: the response sets %d cookies, want none", what, len(got))
	}
}

// checkCleared asserts that a response clears the session cookie.
func checkCleared(t *testing.T, what string, rec *httptest.ResponseRecorder, secure bool) {
	t.Helper()
	c := sessionCookie(t, rec)
	if c.Value != "" || c.MaxAge >= 0 {
		t.Errorf("%s: the cookie has a value of %d bytes and the parsed MaxAge %d, want an empty value and Max-Age=0", what, len(c.Value), c.MaxAge)
	}
	if c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure != secure {
		t.Errorf("%s: the clearing cookie has Path %q, HttpOnly %v, SameSite %v, Secure %v; want /, true, Lax, %v", what, c.Path, c.HttpOnly, c.SameSite, c.Secure, secure)
	}
}

// me asks GET /me with the given credentials.
func (x *site) me(t *testing.T, opts ...option) *httptest.ResponseRecorder {
	t.Helper()
	return get(t, x.s, "/me", opts...)
}

// userID returns the id of the user with that contact.
func (x *site) userID(t *testing.T, contact string) string {
	t.Helper()
	var id string
	if err := x.db.QueryRowContext(t.Context(), "SELECT id::text FROM users WHERE contact = $1", contact).Scan(&id); err != nil {
		t.Fatalf("read the id of the user with the contact: %v", err)
	}
	return id
}

// countUsers returns the number of rows of users.
func (x *site) countUsers(t *testing.T) int {
	t.Helper()
	var n int
	if err := x.db.QueryRowContext(t.Context(), "SELECT count(*) FROM users").Scan(&n); err != nil {
		t.Fatalf("count the users: %v", err)
	}
	return n
}

// AC-03-12: POST /v1/auth/code answers 202 with {"status":"sent"} for an
// unknown contact and for a known one alike: equal status, equal body, equal
// headers apart from X-Request-Id.
func TestAuthCodeAnswers202ForAKnownAndAnUnknownContactAlike(t *testing.T) {
	x := newSite(t, httpx.Config{}, auth.Config{}, nil, nil)
	body := `{"contact":"` + rawEmail + `"}`

	unknown := post(t, x.s, codeRoute, body)
	if n := x.countUsers(t); n != 1 {
		t.Fatalf("users has %d rows after the first code request, want 1", n)
	}
	first, _ := x.rec.Last(email)
	known := post(t, x.s, codeRoute, body)
	if n := x.countUsers(t); n != 1 {
		t.Errorf("users has %d rows after the second code request, want 1", n)
	}
	if second, ok := x.rec.Last(email); !ok || second == "" || first == "" {
		t.Error("a code request did not deliver a code to the canonical contact")
	}

	for what, rec := range map[string]*httptest.ResponseRecorder{"an unknown contact": unknown, "a known contact": known} {
		checkJSON(t, "POST "+codeRoute+" for "+what, rec, http.StatusAccepted, map[string]any{"status": "sent"})
		checkNoStore(t, "POST "+codeRoute+" for "+what, rec)
		checkNoCookie(t, "POST "+codeRoute+" for "+what, rec)
	}
	if unknown.Body.String() != known.Body.String() {
		t.Errorf("the bodies differ: %q for an unknown contact, %q for a known one", unknown.Body.String(), known.Body.String())
	}
	a, b := unknown.Header().Clone(), known.Header().Clone()
	a.Del("X-Request-Id")
	b.Del("X-Request-Id")
	if !maps.EqualFunc(a, b, slices.Equal[[]string]) {
		t.Errorf("the headers differ beyond X-Request-Id: %v for an unknown contact, %v for a known one", a, b)
	}
}

// AC-03-12: POST /v1/auth/verify with the delivered code answers 200 with
// user_id and expires_at and no token in the body, and sets one cookie
// mg_session that is HttpOnly, SameSite=Lax, Path=/, expires with the
// session, is not Secure by default and carries the token. An Authed route
// accepts that cookie, and its value as a bearer token.
func TestAuthVerifySetsTheSessionCookie(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		canonical string
		secure    bool
	}{
		{"an email address", rawEmail, email, false},
		{"a phone number", rawPhone, phone, false},
		{"SecureCookies", rawEmail, email, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			x := newSite(t, httpx.Config{SecureCookies: tc.secure}, auth.Config{}, nil, nil)
			code := x.requestCode(t, tc.raw, tc.canonical)

			rec := post(t, x.s, verifyPath, `{"contact":"`+tc.raw+`","code":"`+code+`"}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s answered %d, want 200; body: %s", verifyPath, rec.Code, rec.Body.Bytes())
			}
			if got := rec.Header().Get("Content-Type"); got != jsonType {
				t.Errorf("Content-Type = %q, want %q", got, jsonType)
			}
			checkNoStore(t, "POST "+verifyPath, rec)

			id := x.userID(t, tc.canonical)
			wantExpiry := authEpoch.Add(720 * time.Hour)
			doc := decodeObject(t, rec.Body.Bytes())
			if len(doc) != 2 {
				t.Errorf("the body is %s, want exactly the members user_id and expires_at", rec.Body.Bytes())
			}
			if doc["user_id"] != id {
				t.Errorf("user_id = %v, want the id of the user, %s", doc["user_id"], id)
			}
			text, _ := doc["expires_at"].(string)
			if at, err := time.Parse(time.RFC3339, text); err != nil || !at.Equal(wantExpiry) {
				t.Errorf("expires_at = %q, want %s in RFC 3339", text, wantExpiry.Format(time.RFC3339))
			}

			c := sessionCookie(t, rec)
			if !tokenForm.MatchString(c.Value) || !strings.HasPrefix(c.Value, id+".") {
				t.Errorf("the value of the cookie has %d bytes and not the form of a token of this user", len(c.Value))
			}
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
				t.Errorf("the cookie has HttpOnly %v, SameSite %v, Path %q, Domain %q; want true, Lax, / and none", c.HttpOnly, c.SameSite, c.Path, c.Domain)
			}
			if c.Secure != tc.secure {
				t.Errorf("the cookie has Secure %v, want %v", c.Secure, tc.secure)
			}
			if !c.Expires.Equal(wantExpiry) {
				t.Errorf("the cookie expires at %v, want with the session at %v", c.Expires, wantExpiry)
			}
			if _, has := doc["token"]; has || strings.Contains(rec.Body.String(), c.Value) || strings.Contains(rec.Body.String(), c.Value[37:]) {
				t.Errorf("the body holds the token or its secret; it travels in Set-Cookie only: %s", rec.Body.Bytes())
			}

			for what, opt := range map[string]option{
				"the session cookie":                  cookie(c.Name, c.Value),
				"the value of the cookie as a bearer": header("Authorization", "Bearer "+c.Value),
			} {
				if me := x.me(t, opt); me.Code != http.StatusOK || me.Body.String() != id {
					t.Errorf("GET /me with %s answered %d and %q, want 200 and the user id", what, me.Code, me.Body.String())
				}
			}
			if me := x.me(t); me.Code != http.StatusUnauthorized {
				t.Errorf("GET /me without credentials answered %d, want 401", me.Code)
			}

			// The code is consumed: a second verification is refused and sets
			// no cookie.
			again := post(t, x.s, verifyPath, `{"contact":"`+tc.raw+`","code":"`+code+`"}`)
			checkProblem(t, "the second verification with the same code", again, http.StatusUnauthorized, "invalid_code")
			checkNoCookie(t, "the second verification with the same code", again)
		})
	}
}

// AC-03-12: POST /v1/auth/logout answers 204 without a body, clears the
// cookie and revokes the session of the request's token, from the cookie or
// from the bearer header: the token no longer authenticates, while another
// session of the user still does. Without a token it answers 204 with the
// cleared cookie too, and a body is ignored.
func TestAuthLogoutClearsTheCookieAndRevokesTheSession(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "not secure"
		if secure {
			name = "SecureCookies"
		}
		t.Run(name, func(t *testing.T) {
			x := newSite(t, httpx.Config{SecureCookies: secure}, auth.Config{}, nil, nil)
			first := x.signIn(t, rawEmail, email)
			second := x.signIn(t, rawEmail, email)
			third := x.signIn(t, rawEmail, email)
			id := x.userID(t, email)

			checkLogout := func(what string, rec *httptest.ResponseRecorder) {
				t.Helper()
				if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
					t.Errorf("%s answered %d with the body %q, want 204 and no body", what, rec.Code, rec.Body.String())
				}
				checkCleared(t, what, rec, secure)
				checkNoStore(t, what, rec)
			}

			checkLogout("logout with the cookie", post(t, x.s, logoutPath, "", cookie(first.Name, first.Value)))
			if me := x.me(t, cookie(first.Name, first.Value)); me.Code != http.StatusUnauthorized {
				t.Errorf("GET /me with the cookie of the revoked session answered %d, want 401", me.Code)
			}
			if me := x.me(t, header("Authorization", "Bearer "+first.Value)); me.Code != http.StatusUnauthorized {
				t.Errorf("GET /me with the revoked token as a bearer answered %d, want 401", me.Code)
			}
			if me := x.me(t, cookie(second.Name, second.Value)); me.Code != http.StatusOK || me.Body.String() != id {
				t.Errorf("GET /me with another session of the user answered %d, want 200: logout revokes one session", me.Code)
			}

			checkLogout("logout with the bearer header and a body", post(t, x.s, logoutPath, `{"anything": [1, 2`, header("Authorization", "Bearer "+second.Value)))
			if me := x.me(t, cookie(second.Name, second.Value)); me.Code != http.StatusUnauthorized {
				t.Errorf("GET /me after a logout with the bearer header answered %d, want 401", me.Code)
			}

			checkLogout("logout without a token", post(t, x.s, logoutPath, ""))
			checkLogout("logout with a revoked token", post(t, x.s, logoutPath, "", cookie(first.Name, first.Value)))
			checkLogout("logout with a malformed token", post(t, x.s, logoutPath, "", cookie(auth.CookieName, "zz-not-a-token")))
			if me := x.me(t, cookie(third.Name, third.Value)); me.Code != http.StatusOK || me.Body.String() != id {
				t.Errorf("GET /me with the third session answered %d, want 200: no logout named it", me.Code)
			}
		})
	}
}

// AC-03-13: no log line written during a full sign-in contains the code, the
// token, its secret or the contact, raw or canonical, and there is exactly
// one "http request" line per request, each with the pattern of its route.
func TestAuthRoutesLogNoCodeTokenOrContact(t *testing.T) {
	// Twelve digits cannot be mistaken for a part of a timestamp or an id.
	x := newSite(t, httpx.Config{}, auth.Config{CodeLength: 12}, nil, nil)
	requests := 0
	count := func(rec *httptest.ResponseRecorder, want int) *httptest.ResponseRecorder {
		t.Helper()
		requests++
		if rec.Code != want {
			t.Fatalf("request %d of the sign-in answered %d, want %d; body: %s", requests, rec.Code, want, rec.Body.Bytes())
		}
		return rec
	}

	var codes, tokens []string
	for _, who := range []struct{ raw, canonical string }{{rawEmail, email}, {rawPhone, phone}} {
		count(post(t, x.s, codeRoute, `{"contact":"`+who.raw+`"}`), http.StatusAccepted)
		code, _ := x.rec.Last(who.canonical)
		if len(code) != 12 {
			t.Fatalf("the delivered code has %d characters, want 12", len(code))
		}
		wrong := "9" + code[1:]
		if code[0] == '9' {
			wrong = "0" + code[1:]
		}
		count(post(t, x.s, verifyPath, `{"contact":"`+who.raw+`","code":"`+wrong+`"}`), http.StatusUnauthorized)
		c := sessionCookie(t, count(post(t, x.s, verifyPath, `{"contact":"`+who.raw+`","code":"`+code+`"}`), http.StatusOK))
		count(x.me(t, cookie(c.Name, c.Value)), http.StatusOK)
		count(x.me(t, header("Authorization", "Bearer "+c.Value)), http.StatusOK)
		count(post(t, x.s, logoutPath, "", cookie(c.Name, c.Value)), http.StatusNoContent)
		count(x.me(t, cookie(c.Name, c.Value)), http.StatusUnauthorized)
		codes = append(codes, code, wrong)
		tokens = append(tokens, c.Value)
	}
	count(post(t, x.s, codeRoute, `{"contact":"zz-nobody-7f3a"}`), http.StatusBadRequest)
	count(post(t, x.s, verifyPath, `{"contact":"zz-nobody-7f3a","code":"121212121212"}`), http.StatusBadRequest)
	count(post(t, x.s, verifyPath, `{"contact":"stranger-7f3a@example.com","code":"343434343434"}`), http.StatusUnauthorized)
	count(post(t, x.s, codeRoute, `{"contact":"zz-broken-7f3a"`), http.StatusBadRequest)

	text := x.logs.String()
	lower := strings.ToLower(text)
	forbidden := map[string]string{
		"the canonical email address":      email,
		"the local part of the address":    "guest-7f3a",
		"the canonical phone number":       phone,
		"the digits of the phone number":   "1700000000",
		"the raw phone number":             strings.ToLower(rawPhone),
		"an invalid contact":               "zz-nobody-7f3a",
		"a contact without a user":         "stranger-7f3a",
		"a part of a malformed body":       "zz-broken-7f3a",
		"a code of a refused verification": "121212121212",
		"a code for an unknown contact":    "343434343434",
	}
	for i, code := range codes {
		forbidden["code "+string(rune('a'+i))] = code
	}
	for i, token := range tokens {
		forbidden["token "+string(rune('a'+i))] = strings.ToLower(token)
		forbidden["the secret of token "+string(rune('a'+i))] = strings.ToLower(token[37:])
	}
	for what, value := range forbidden {
		if strings.Contains(lower, value) {
			t.Errorf("the log holds %s:\n%s", what, text)
		}
	}

	records := x.logs.requestRecords(t)
	if len(records) != requests {
		t.Fatalf("the log holds %d records \"http request\" for %d requests, want one each:\n%s", len(records), requests, text)
	}
	patterns := map[string]int{}
	for _, rec := range records {
		pattern, _ := rec["pattern"].(string)
		patterns[pattern]++
		for name := range rec {
			if !requestRecordMembers[name] {
				t.Errorf("a request record has the member %q, want none beyond the contract: %v", name, rec)
			}
		}
	}
	want := map[string]int{"POST " + codeRoute: 4, "POST " + verifyPath: 6, "POST " + logoutPath: 2, "GET /me": 6}
	if !maps.Equal(patterns, want) {
		t.Errorf("the request records have the patterns %v, want %v", patterns, want)
	}
	if n := len(x.logs.records(t, "auth request failed")); n != 0 {
		t.Errorf("the log holds %d records \"auth request failed\" although no request answered 500 or 503", n)
	}
}

// AC-03-20: POST /v1/auth/code maps each failure to its status and problem
// code, with Cache-Control: no-store and without a cookie.
func TestAuthCodeMapsEachErrorToItsProblem(t *testing.T) {
	x := newSite(t, httpx.Config{MaxBodyBytes: 256}, auth.Config{}, nil, nil)
	tests := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"an empty body", ``, http.StatusBadRequest, "invalid_json"},
		{"a malformed body", `{"contact":`, http.StatusBadRequest, "invalid_json"},
		{"a body that is not an object", `"` + email + `"`, http.StatusBadRequest, "invalid_json"},
		{"an unknown member", `{"contact":"` + email + `","x":1}`, http.StatusBadRequest, "invalid_json"},
		{"the member of the other route", `{"contact":"` + email + `","code":"048213"}`, http.StatusBadRequest, "invalid_json"},
		{"a member name in another case", `{"Contact":"` + email + `"}`, http.StatusBadRequest, "invalid_json"},
		{"a contact of the wrong type", `{"contact":1700000000}`, http.StatusBadRequest, "invalid_json"},
		{"trailing data", `{"contact":"` + email + `"} {}`, http.StatusBadRequest, "invalid_json"},
		{"an object without a contact", `{}`, http.StatusBadRequest, "invalid_contact"},
		{"an empty contact", `{"contact":""}`, http.StatusBadRequest, "invalid_contact"},
		{"a contact that is neither an address nor a number", `{"contact":"nope"}`, http.StatusBadRequest, "invalid_contact"},
		{"a phone number without a country code", `{"contact":"01700000000"}`, http.StatusBadRequest, "invalid_contact"},
		{"a body over MaxBodyBytes", `{"contact":"` + strings.Repeat("a", 300) + `@example.com"}`, http.StatusRequestEntityTooLarge, "body_too_large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(t, x.s, codeRoute, tc.body)
			checkProblem(t, "POST "+codeRoute, rec, tc.status, tc.code)
			checkNoStore(t, "POST "+codeRoute, rec)
			checkNoCookie(t, "POST "+codeRoute, rec)
		})
	}
	if n := x.countUsers(t); n != 0 {
		t.Errorf("users has %d rows after refused code requests, want 0", n)
	}
	if _, ok := x.rec.Last(email); ok {
		t.Error("a refused code request delivered a code")
	}
	if n := len(x.logs.records(t, "auth request failed")); n != 0 {
		t.Errorf("the log holds %d records \"auth request failed\" for requests answered 400 and 413, want none", n)
	}

	t.Run("the routes answer POST only", func(t *testing.T) {
		for _, path := range []string{codeRoute, verifyPath, logoutPath} {
			rec := get(t, x.s, path)
			checkProblem(t, "GET "+path, rec, http.StatusMethodNotAllowed, "method_not_allowed")
			if got := allowed(rec.Header()); !slices.Equal(got, []string{"POST"}) {
				t.Errorf("GET %s: Allow lists %q, want POST", path, got)
			}
		}
	})

	t.Run("the routes are behind the cross-origin protection and not behind Authed", func(t *testing.T) {
		rec := post(t, x.s, codeRoute, `{"contact":"`+email+`"}`, header("Sec-Fetch-Site", "cross-site"))
		checkProblem(t, "a cross-site POST "+codeRoute, rec, http.StatusForbidden, "cross_origin")
		if _, ok := x.rec.Last(email); ok {
			t.Error("a cross-site code request delivered a code")
		}
		if rec := post(t, x.s, codeRoute, `{"contact":"`+email+`"}`, header("Sec-Fetch-Site", "same-origin")); rec.Code != http.StatusAccepted {
			t.Errorf("a same-origin POST %s without a session answered %d, want 202", codeRoute, rec.Code)
		}
	})
}

// AC-03-20: when the sender fails, POST /v1/auth/code answers 503 as the
// problem delivery_failed and logs "auth request failed"; the response holds
// no part of the sender's error and the log no contact.
func TestAuthCodeAnswers503WhenDeliveryFails(t *testing.T) {
	x := newSite(t, httpx.Config{}, auth.Config{}, failingSender{}, nil)
	rec := post(t, x.s, codeRoute, `{"contact":"`+rawEmail+`"}`)
	checkProblem(t, "POST "+codeRoute+" with a failing sender", rec, http.StatusServiceUnavailable, "delivery_failed")
	checkNoStore(t, "POST "+codeRoute+" with a failing sender", rec)
	checkNoCookie(t, "POST "+codeRoute+" with a failing sender", rec)
	if strings.Contains(rec.Body.String(), "zz-send-7f3a") || strings.Contains(rec.Body.String(), "guest-7f3a") {
		t.Errorf("the body of the 503 holds the sender's error or the contact: %s", rec.Body.String())
	}
	checkAuthFailureLogged(t, x.logs, 1)
}

// checkAuthFailureLogged asserts that the log holds n records "auth request
// failed", each at ERROR with the attribute error, and no contact.
func checkAuthFailureLogged(t *testing.T, logs *logBuffer, n int) {
	t.Helper()
	failed := logs.records(t, "auth request failed")
	if len(failed) != n {
		t.Fatalf("the log holds %d records \"auth request failed\", want %d:\n%s", len(failed), n, logs.String())
	}
	for _, rec := range failed {
		if rec["level"] != "ERROR" {
			t.Errorf("the record \"auth request failed\" has the level %v, want ERROR", rec["level"])
		}
		if _, ok := rec["error"]; !ok {
			t.Errorf("the record \"auth request failed\" has no member error: %v", rec)
		}
	}
	if lower := strings.ToLower(logs.String()); strings.Contains(lower, "guest-7f3a") || strings.Contains(lower, "1700000000") {
		t.Errorf("the log holds a contact:\n%s", logs.String())
	}
}

// AC-03-20: when the database fails, the auth routes answer 500 as the
// problem internal and log "auth request failed"; a failed verification sets
// no cookie, and a failed logout still clears it.
func TestAuthRoutesAnswer500WhenTheDatabaseFails(t *testing.T) {
	x := newSite(t, httpx.Config{}, auth.Config{}, nil, closedPool(t))
	const token = "018f3a4e-7b1c-7d2e-8f30-123456789abc.AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

	rec := post(t, x.s, codeRoute, `{"contact":"`+rawEmail+`"}`)
	checkProblem(t, "POST "+codeRoute+" on a closed pool", rec, http.StatusInternalServerError, "internal")
	checkNoStore(t, "POST "+codeRoute+" on a closed pool", rec)
	checkNoCookie(t, "POST "+codeRoute+" on a closed pool", rec)
	if _, ok := x.rec.Last(email); ok {
		t.Error("a code request that failed in the database delivered a code")
	}
	checkAuthFailureLogged(t, x.logs, 1)

	rec = post(t, x.s, verifyPath, `{"contact":"`+rawEmail+`","code":"048213"}`)
	checkProblem(t, "POST "+verifyPath+" on a closed pool", rec, http.StatusInternalServerError, "internal")
	checkNoStore(t, "POST "+verifyPath+" on a closed pool", rec)
	checkNoCookie(t, "POST "+verifyPath+" on a closed pool", rec)
	checkAuthFailureLogged(t, x.logs, 2)

	rec = post(t, x.s, logoutPath, "", cookie(auth.CookieName, token))
	checkProblem(t, "POST "+logoutPath+" on a closed pool", rec, http.StatusInternalServerError, "internal")
	checkNoStore(t, "POST "+logoutPath+" on a closed pool", rec)
	checkCleared(t, "POST "+logoutPath+" on a closed pool", rec, false)
	checkAuthFailureLogged(t, x.logs, 3)

	rec = x.me(t, cookie(auth.CookieName, token))
	checkProblem(t, "GET /me on a closed pool", rec, http.StatusInternalServerError, "internal")
	checkAuthFailureLogged(t, x.logs, 4)
	if strings.Contains(x.logs.String(), token) || strings.Contains(x.logs.String(), token[37:]) {
		t.Errorf("the log holds the token of a failed request:\n%s", x.logs.String())
	}

	// Without a token there is nothing to revoke: the logout succeeds.
	rec = post(t, x.s, logoutPath, "")
	if rec.Code != http.StatusNoContent {
		t.Errorf("POST %s without a token on a closed pool answered %d, want 204", logoutPath, rec.Code)
	}
	checkCleared(t, "POST "+logoutPath+" without a token", rec, false)
}

// AC-03-20: POST /v1/auth/verify maps each failure to its status and problem
// code: a wrong code 401 invalid_code, an expired one 401 code_expired, an
// exhausted one 429 too_many_attempts, an invalid contact 400
// invalid_contact, an invalid body 400 invalid_json, a body over the cap
// 413. None of them sets a cookie; each has Cache-Control: no-store.
func TestAuthVerifyMapsEachErrorToItsProblem(t *testing.T) {
	x := newSite(t, httpx.Config{MaxBodyBytes: 256}, auth.Config{MaxAttempts: 2}, nil, nil)
	check := func(what, body string, status int, code string) {
		t.Helper()
		rec := post(t, x.s, verifyPath, body)
		checkProblem(t, what, rec, status, code)
		checkNoStore(t, what, rec)
		checkNoCookie(t, what, rec)
	}
	verify := func(contact, code string) string { return `{"contact":"` + contact + `","code":"` + code + `"}` }

	check("an empty body", ``, http.StatusBadRequest, "invalid_json")
	check("a malformed body", `{"contact":"`+email+`","code":`, http.StatusBadRequest, "invalid_json")
	check("an unknown member", `{"contact":"`+email+`","code":"048213","remember":true}`, http.StatusBadRequest, "invalid_json")
	check("a code of the wrong type", `{"contact":"`+email+`","code":48213}`, http.StatusBadRequest, "invalid_json")
	check("a duplicate member", `{"contact":"`+email+`","code":"048213","code":"048213"}`, http.StatusBadRequest, "invalid_json")
	check("a body over MaxBodyBytes", verify(email, strings.Repeat("1", 300)), http.StatusRequestEntityTooLarge, "body_too_large")
	check("an invalid contact", verify("nope", "048213"), http.StatusBadRequest, "invalid_contact")
	check("an object without members", `{}`, http.StatusBadRequest, "invalid_contact")
	check("a contact without a user", verify("stranger-7f3a@example.com", "048213"), http.StatusUnauthorized, "invalid_code")

	code := x.requestCode(t, rawEmail, email)
	wrong := "9" + code[1:]
	if code[0] == '9' {
		wrong = "0" + code[1:]
	}
	check("a wrong code", verify(email, wrong), http.StatusUnauthorized, "invalid_code")
	check("a contact without a code", `{"contact":"`+email+`"}`, http.StatusUnauthorized, "invalid_code")
	check("the right code after MaxAttempts wrong ones", verify(email, code), http.StatusTooManyRequests, "too_many_attempts")
	check("a wrong code after MaxAttempts wrong ones", verify(rawEmail, wrong), http.StatusTooManyRequests, "too_many_attempts")

	code = x.requestCode(t, rawPhone, phone)
	x.setClock(authEpoch.Add(10 * time.Minute))
	check("the right code at its expiry", verify(phone, code), http.StatusUnauthorized, "code_expired")
	check("a wrong code at its expiry", verify(rawPhone, "000000"), http.StatusUnauthorized, "code_expired")

	if n := len(x.logs.records(t, "auth request failed")); n != 0 {
		t.Errorf("the log holds %d records \"auth request failed\" for requests answered 400, 401, 413 and 429, want none", n)
	}

	// After all those refusals a fresh code still signs in.
	x.setClock(authEpoch.Add(11 * time.Minute))
	c := x.signIn(t, rawPhone, phone)
	if me := x.me(t, cookie(c.Name, c.Value)); me.Code != http.StatusOK {
		t.Errorf("GET /me after a sign-in that followed the refusals answered %d, want 200", me.Code)
	}
}
