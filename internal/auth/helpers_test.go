package auth_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"marigold/internal/auth"
	"marigold/internal/auth/otp"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// epoch is the instant T of the clock the tests own: a whole second.
var epoch = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

// timeLayout is the layout of every instant in users.auth.
const timeLayout = "2006-01-02T15:04:05Z"

// Invented contacts, raw as a person types them and in their canonical form.
const (
	emailRaw = " Guest-7F3A@Example.com "
	email    = "guest-7f3a@example.com"
	phoneRaw = "+880 (1700) 000-000"
	phone    = "+8801700000000"
)

// The errors the fakes of this package fail with.
var (
	errBoom = errors.New("auth_test: the sender failed")
	errRand = errors.New("auth_test: the random source failed")
)

// clock is the clock a test owns and a Service reads through Config.Now.
type clock struct{ at atomic.Pointer[time.Time] }

func newClock(at time.Time) *clock {
	c := &clock{}
	c.Set(at)
	return c
}

func (c *clock) Now() time.Time { return *c.at.Load() }

func (c *clock) Set(at time.Time) { c.at.Store(&at) }

func (c *clock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

// fixture is a Service on a private schema with a recorder and a fixed clock.
type fixture struct {
	db    *sql.DB
	rec   *otp.Recorder
	clock *clock
	svc   *auth.Service
}

// newFixture returns a Service with cfg on storetest.DB(t). The clock of the
// fixture is used unless cfg brings its own.
func newFixture(t *testing.T, cfg auth.Config) *fixture {
	t.Helper()
	f := &fixture{db: storetest.DB(t), rec: otp.NewRecorder(), clock: newClock(epoch)}
	if cfg.Now == nil {
		cfg.Now = f.clock.Now
	}
	f.svc = auth.New(f.db, f.rec, cfg)
	return f
}

// service returns another Service on the database and the recorder of f.
func (f *fixture) service(cfg auth.Config) *auth.Service {
	if cfg.Now == nil {
		cfg.Now = f.clock.Now
	}
	return auth.New(f.db, f.rec, cfg)
}

// schemaOf returns the private schema of a pool that storetest made.
func schemaOf(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read the current schema: %v", err)
	}
	if schema == "" {
		t.Fatal("the current schema is empty")
	}
	return schema
}

// closedPool returns a pool that store.Open made on the private schema of db
// and that is closed already: every query on it fails.
func closedPool(t *testing.T, db *sql.DB) *sql.DB {
	t.Helper()
	pool, err := store.Open(t.Context(), storetest.DSN(t), store.Options{SearchPath: schemaOf(t, db) + ",public"})
	if err != nil {
		t.Fatalf("store.Open on the private schema: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("close the second pool: %v", err)
	}
	return pool
}

// otpDoc, sessionDoc and identityDoc are the identity document of the
// contract. It is decoded with unknown members rejected, so a member the
// contract does not name fails the test.
type otpDoc struct {
	Hash      string `json:"hash"`
	ExpiresAt string `json:"expires_at"`
	Attempts  int    `json:"attempts"`
}

type sessionDoc struct {
	Hash      string `json:"hash"`
	ExpiresAt string `json:"expires_at"`
	CreatedAt string `json:"created_at"`
}

type identityDoc struct {
	OTP      *otpDoc      `json:"otp"`
	Sessions []sessionDoc `json:"sessions"`
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// readAuth returns users.auth of contact as PostgreSQL prints it, and decoded.
// It asserts what holds for every identity document: only the members of the
// contract, hashes of 64 lower-case hexadecimal digits, instants in the layout
// of the contract.
func readAuth(t *testing.T, db *sql.DB, contact string) (string, identityDoc) {
	t.Helper()
	var text string
	if err := db.QueryRowContext(t.Context(), "SELECT auth::text FROM users WHERE contact = $1", contact).Scan(&text); err != nil {
		t.Fatalf("read users.auth of the contact: %v", err)
	}
	var doc identityDoc
	if err := json.Unmarshal([]byte(text), &doc, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("users.auth is not the identity document of the contract: %v\n%s", err, text)
	}
	checkInstant := func(what, value string) {
		t.Helper()
		at, err := time.Parse(timeLayout, value)
		if err != nil {
			t.Errorf("%s is %q, want the layout %q", what, value, timeLayout)
			return
		}
		if at.Format(timeLayout) != value {
			t.Errorf("%s is %q, want a whole second in UTC", what, value)
		}
	}
	if doc.OTP != nil {
		if !hashPattern.MatchString(doc.OTP.Hash) {
			t.Errorf("otp.hash is %q, want 64 lower-case hexadecimal digits", doc.OTP.Hash)
		}
		checkInstant("otp.expires_at", doc.OTP.ExpiresAt)
	}
	for i, s := range doc.Sessions {
		if !hashPattern.MatchString(s.Hash) {
			t.Errorf("sessions[%d].hash is %q, want 64 lower-case hexadecimal digits", i, s.Hash)
		}
		checkInstant("sessions[].expires_at", s.ExpiresAt)
		checkInstant("sessions[].created_at", s.CreatedAt)
	}
	return text, doc
}

// hasMember reports whether the JSON object text has the member name.
func hasMember(t *testing.T, text, name string) bool {
	t.Helper()
	var members map[string]jsontext.Value
	if err := json.Unmarshal([]byte(text), &members); err != nil {
		t.Fatalf("users.auth is not a JSON object: %v\n%s", err, text)
	}
	_, ok := members[name]
	return ok
}

// stamp formats an instant as users.auth holds it.
func stamp(at time.Time) string { return at.UTC().Truncate(time.Second).Format(timeLayout) }

// sha256Hex returns the SHA-256 of b as 64 lower-case hexadecimal digits.
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// countUsers returns the number of rows of users.
func countUsers(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM users").Scan(&n); err != nil {
		t.Fatalf("count the users: %v", err)
	}
	return n
}

// userID returns the id of the user with that contact in canonical text form.
func userID(t *testing.T, db *sql.DB, contact string) string {
	t.Helper()
	var id string
	if err := db.QueryRowContext(t.Context(), "SELECT id::text FROM users WHERE contact = $1", contact).Scan(&id); err != nil {
		t.Fatalf("read the id of the user with the contact: %v", err)
	}
	return id
}

// requestCode calls RequestCode with raw and returns the code the recorder
// holds for the canonical contact.
func (f *fixture) requestCode(t *testing.T, raw, canonical string) string {
	t.Helper()
	if err := f.svc.RequestCode(t.Context(), raw); err != nil {
		t.Fatalf("RequestCode returned the error %v, want nil", err)
	}
	code, ok := f.rec.Last(canonical)
	if !ok || code == "" {
		t.Fatalf("the recorder holds no code for the canonical contact after RequestCode")
	}
	return code
}

// signIn requests a code for raw and verifies it.
func (f *fixture) signIn(t *testing.T, raw, canonical string) (string, auth.Session) {
	t.Helper()
	code := f.requestCode(t, raw, canonical)
	token, sess, err := f.svc.VerifyCode(t.Context(), raw, code)
	if err != nil {
		t.Fatalf("VerifyCode with the delivered code returned the error %v, want nil", err)
	}
	if token == "" {
		t.Fatal("VerifyCode returned an empty token and a nil error")
	}
	return token, sess
}

var tokenPattern = regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.([A-Za-z0-9_-]{43})$`)

// splitToken asserts the form of a token (36 characters of user id, a dot, 43
// characters that decode to 32 bytes: 80 bytes) and returns its two parts.
func splitToken(t *testing.T, token string) (id string, secret []byte) {
	t.Helper()
	m := tokenPattern.FindStringSubmatch(token)
	if m == nil || len(token) != 80 {
		t.Fatalf("the token has %d bytes and not the form <user id>.<43 characters of base64url>", len(token))
	}
	secret, err := base64.RawURLEncoding.DecodeString(m[2])
	if err != nil || len(secret) != 32 {
		t.Fatalf("the secret of the token decodes to %d bytes (%v), want 32", len(secret), err)
	}
	return m[1], secret
}

// wrongCodes returns three codes that are not code: another digit, a longer
// one and the empty one.
func wrongCodes(code string) []string {
	first := byte('0' + (code[0]-'0'+1)%10)
	return []string{string(first) + code[1:], code + "0", ""}
}

// checkFailure asserts the result of a VerifyCode that must fail with want: an
// empty token and the zero Session next to the error.
func checkFailure(t *testing.T, what string, token string, sess auth.Session, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s returned the error %v, want one that is %v", what, err, want)
	}
	if token != "" {
		t.Errorf("%s returned a token of %d bytes next to its error, want \"\"", what, len(token))
	}
	if sess != (auth.Session{}) {
		t.Errorf("%s returned the session %+v next to its error, want the zero Session", what, sess)
	}
}

// checkSession asserts that Authenticate accepts token and returns want.
func checkSession(t *testing.T, svc *auth.Service, what, token string, want auth.Session) {
	t.Helper()
	got, err := svc.Authenticate(t.Context(), token)
	if err != nil {
		t.Errorf("Authenticate(%s) returned the error %v, want nil", what, err)
		return
	}
	if got.UserID != want.UserID || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("Authenticate(%s) = %+v, want %+v", what, got, want)
	}
}

// checkUnauthenticated asserts that Authenticate refuses token with
// ErrUnauthenticated and the zero Session.
func checkUnauthenticated(t *testing.T, svc *auth.Service, what, token string) {
	t.Helper()
	got, err := svc.Authenticate(t.Context(), token)
	if !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("Authenticate(%s) returned the error %v, want ErrUnauthenticated", what, err)
	}
	if got != (auth.Session{}) {
		t.Errorf("Authenticate(%s) returned the session %+v next to its error, want the zero Session", what, got)
	}
}

// sent is one call of a countingSender.
type sent struct{ contact, code string }

// countingSender is a Sender that records every call in order and fails with
// err when that is not nil.
type countingSender struct {
	mu    sync.Mutex
	calls []sent
	err   error
}

func (s *countingSender) Send(_ context.Context, contact, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, sent{contact, code})
	return s.err
}

func (s *countingSender) Calls() []sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}
