package auth_test

import (
	"crypto/rand"
	"errors"
	"regexp"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"marigold/internal/auth"
)

var sixDigits = regexp.MustCompile(`^[0-9]{6}$`)

// AC-03-8: RequestCode with a raw contact creates one user with the canonical
// contact and delivers six digits to it; VerifyCode with the delivered code
// returns a token "<user id>.<43 characters>" and the session of that user,
// expiring 720 hours after the clock; Authenticate accepts the token and
// returns the same session; the code cannot be used twice.
func TestVerifyCodeSignsInWithTheDeliveredCode(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		canonical string
	}{
		{"an email address", emailRaw, email},
		{"a phone number", phoneRaw, phone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, auth.Config{})
			ctx := t.Context()

			if err := f.svc.RequestCode(ctx, tc.raw); err != nil {
				t.Fatalf("RequestCode returned the error %v, want nil", err)
			}
			code, ok := f.rec.Last(tc.canonical)
			if !ok || !sixDigits.MatchString(code) {
				t.Fatalf("the code delivered to the canonical contact is %q (%v), want six digits", code, ok)
			}
			if _, ok := f.rec.Last(tc.raw); ok && tc.raw != tc.canonical {
				t.Error("a code was delivered to the raw contact, want the canonical one only")
			}
			if n := countUsers(t, f.db); n != 1 {
				t.Fatalf("users has %d rows after the first RequestCode, want 1", n)
			}
			id := userID(t, f.db, tc.canonical)

			text, doc := readAuth(t, f.db, tc.canonical)
			if doc.OTP == nil {
				t.Fatalf("users.auth has no otp after RequestCode: %s", text)
			}
			if doc.OTP.Hash != sha256Hex([]byte(code)) {
				t.Error("otp.hash is not the SHA-256 of the ASCII bytes of the delivered code")
			}
			if want := stamp(epoch.Add(10 * time.Minute)); doc.OTP.ExpiresAt != want {
				t.Errorf("otp.expires_at = %q, want %q: the clock plus the default CodeTTL", doc.OTP.ExpiresAt, want)
			}
			if doc.OTP.Attempts != 0 {
				t.Errorf("otp.attempts = %d after RequestCode, want 0", doc.OTP.Attempts)
			}
			if len(doc.Sessions) != 0 {
				t.Errorf("users.auth holds %d sessions before any verification, want none", len(doc.Sessions))
			}

			token, sess, err := f.svc.VerifyCode(ctx, tc.raw, code)
			if err != nil {
				t.Fatalf("VerifyCode with the delivered code returned the error %v, want nil", err)
			}
			tokenID, secret := splitToken(t, token)
			if tokenID != id {
				t.Errorf("the token names the user %s, want the id of the row, %s", tokenID, id)
			}
			if sess.UserID.String() != id {
				t.Errorf("Session.UserID = %v, want the id of the row, %s", sess.UserID, id)
			}
			wantExpiry := epoch.Add(720 * time.Hour)
			if !sess.ExpiresAt.Equal(wantExpiry) {
				t.Errorf("Session.ExpiresAt = %v, want %v: the clock plus the default SessionTTL", sess.ExpiresAt, wantExpiry)
			}
			if _, offset := sess.ExpiresAt.Zone(); offset != 0 || sess.ExpiresAt.Nanosecond() != 0 {
				t.Errorf("Session.ExpiresAt = %v, want a whole second in UTC", sess.ExpiresAt)
			}

			checkSession(t, f.svc, "the new token", token, sess)

			text, doc = readAuth(t, f.db, tc.canonical)
			if hasMember(t, text, "otp") {
				t.Errorf("users.auth still has the member otp after a successful verification: the code is consumed")
			}
			if len(doc.Sessions) != 1 {
				t.Fatalf("users.auth holds %d sessions after one verification, want 1", len(doc.Sessions))
			}
			s := doc.Sessions[0]
			if s.Hash != sha256Hex(secret) {
				t.Error("sessions[0].hash is not the SHA-256 of the 32 secret bytes of the token")
			}
			if s.ExpiresAt != "2027-01-31T12:00:00Z" || s.CreatedAt != "2027-01-01T12:00:00Z" {
				t.Errorf("sessions[0] has expires_at %q and created_at %q, want 2027-01-31T12:00:00Z and 2027-01-01T12:00:00Z", s.ExpiresAt, s.CreatedAt)
			}

			again, againSess, err := f.svc.VerifyCode(ctx, tc.raw, code)
			checkFailure(t, "the second VerifyCode with the same code", again, againSess, err, auth.ErrInvalidCode)
			checkSession(t, f.svc, "the token after the second VerifyCode", token, sess)
			if n := countUsers(t, f.db); n != 1 {
				t.Errorf("users has %d rows after the sign-in, want 1", n)
			}
		})
	}
}

// AC-03-8: VerifyCode accepts the canonical contact for a code that was
// requested with the raw one, and the other way round.
func TestVerifyCodeNormalisesItsContact(t *testing.T) {
	f := newFixture(t, auth.Config{})
	code := f.requestCode(t, email, email)
	if _, _, err := f.svc.VerifyCode(t.Context(), emailRaw, code); err != nil {
		t.Errorf("VerifyCode with the raw contact for a code requested with the canonical one returned %v, want nil", err)
	}
	code = f.requestCode(t, emailRaw, email)
	if _, _, err := f.svc.VerifyCode(t.Context(), email, code); err != nil {
		t.Errorf("VerifyCode with the canonical contact for a code requested with the raw one returned %v, want nil", err)
	}
	if n := countUsers(t, f.db); n != 1 {
		t.Errorf("users has %d rows, want 1: both spellings are one contact", n)
	}
}

// AC-03-9: for a contact no user has, and for a user without a pending code,
// VerifyCode returns ErrInvalidCode and writes nothing.
func TestVerifyCodeWithoutAPendingCodeIsInvalid(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()

	token, sess, err := f.svc.VerifyCode(ctx, "nobody-7f3a@example.com", "048213")
	checkFailure(t, "VerifyCode for an unknown contact", token, sess, err, auth.ErrInvalidCode)
	if n := countUsers(t, f.db); n != 0 {
		t.Errorf("users has %d rows after VerifyCode for an unknown contact, want 0: it writes nothing", n)
	}

	// A user whose code is consumed has no pending code.
	code := f.requestCode(t, email, email)
	if _, _, err := f.svc.VerifyCode(ctx, email, code); err != nil {
		t.Fatalf("VerifyCode with the delivered code returned the error %v, want nil", err)
	}
	before, _ := readAuth(t, f.db, email)
	for _, attempt := range []string{code, "000000", ""} {
		token, sess, err := f.svc.VerifyCode(ctx, email, attempt)
		checkFailure(t, "VerifyCode for a user without a pending code", token, sess, err, auth.ErrInvalidCode)
	}
	if after, _ := readAuth(t, f.db, email); after != before {
		t.Errorf("VerifyCode without a pending code changed users.auth from\n%s\nto\n%s", before, after)
	}
}

// AC-03-9: a contact that does not normalise is ErrInvalidContact, with an
// empty token and the zero Session, and nothing is written.
func TestVerifyCodeRejectsAnInvalidContact(t *testing.T) {
	f := newFixture(t, auth.Config{})
	for _, contact := range []string{"", "   ", "nope", "a@b", "01700000000", "+1234567"} {
		token, sess, err := f.svc.VerifyCode(t.Context(), contact, "048213")
		checkFailure(t, "VerifyCode with an invalid contact", token, sess, err, auth.ErrInvalidContact)
	}
	if n := countUsers(t, f.db); n != 0 {
		t.Errorf("users has %d rows after VerifyCode with invalid contacts, want 0", n)
	}
}

// AC-03-9: with MaxAttempts 3, each of three wrong codes returns
// ErrInvalidCode and counts in otp.attempts; after them every code, the right
// one included, returns ErrTooManyAttempts and nothing changes any more. A
// new RequestCode resets the count: two wrong codes, then the right one
// succeeds.
func TestVerifyCodeCountsWrongCodesAndLocksAfterMaxAttempts(t *testing.T) {
	f := newFixture(t, auth.Config{MaxAttempts: 3})
	ctx := t.Context()
	code := f.requestCode(t, email, email)

	for i, wrong := range wrongCodes(code) {
		token, sess, err := f.svc.VerifyCode(ctx, email, wrong)
		checkFailure(t, "VerifyCode with a wrong code", token, sess, err, auth.ErrInvalidCode)
		if errors.Is(err, auth.ErrTooManyAttempts) {
			t.Errorf("wrong code %d of 3 is already ErrTooManyAttempts", i+1)
		}
		_, doc := readAuth(t, f.db, email)
		if doc.OTP == nil || doc.OTP.Attempts != i+1 {
			t.Fatalf("after %d wrong codes users.auth holds the otp %+v, want attempts %d", i+1, doc.OTP, i+1)
		}
		if doc.OTP.Hash != sha256Hex([]byte(code)) {
			t.Error("a wrong code changed otp.hash")
		}
	}

	locked, _ := readAuth(t, f.db, email)
	for _, attempt := range []string{code, code, wrongCodes(code)[0]} {
		token, sess, err := f.svc.VerifyCode(ctx, email, attempt)
		checkFailure(t, "VerifyCode after MaxAttempts wrong codes", token, sess, err, auth.ErrTooManyAttempts)
	}
	if after, _ := readAuth(t, f.db, email); after != locked {
		t.Errorf("VerifyCode on an exhausted code changed users.auth from\n%s\nto\n%s", locked, after)
	}

	fresh := f.requestCode(t, email, email)
	if _, doc := readAuth(t, f.db, email); doc.OTP == nil || doc.OTP.Attempts != 0 {
		t.Fatalf("after a new RequestCode users.auth holds the otp %+v, want attempts 0", doc.OTP)
	}
	for _, wrong := range wrongCodes(fresh)[:2] {
		token, sess, err := f.svc.VerifyCode(ctx, email, wrong)
		checkFailure(t, "VerifyCode with a wrong code after the reset", token, sess, err, auth.ErrInvalidCode)
	}
	token, sess, err := f.svc.VerifyCode(ctx, email, fresh)
	if err != nil {
		t.Fatalf("the right code after two wrong ones of three returned the error %v, want nil", err)
	}
	checkSession(t, f.svc, "the token", token, sess)
}

// AC-03-9: the default MaxAttempts is 5: the right code succeeds after four
// wrong ones, and is ErrTooManyAttempts after five.
func TestVerifyCodeDefaultMaxAttemptsIsFive(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()

	code := f.requestCode(t, email, email)
	wrong := wrongCodes(code)[0]
	for range 4 {
		token, sess, err := f.svc.VerifyCode(ctx, email, wrong)
		checkFailure(t, "VerifyCode with a wrong code", token, sess, err, auth.ErrInvalidCode)
	}
	if _, _, err := f.svc.VerifyCode(ctx, email, code); err != nil {
		t.Fatalf("the right code after four wrong ones returned the error %v, want nil", err)
	}

	code = f.requestCode(t, phone, phone)
	wrong = wrongCodes(code)[0]
	for range 5 {
		token, sess, err := f.svc.VerifyCode(ctx, phone, wrong)
		checkFailure(t, "VerifyCode with a wrong code", token, sess, err, auth.ErrInvalidCode)
	}
	token, sess, err := f.svc.VerifyCode(ctx, phone, code)
	checkFailure(t, "the right code after five wrong ones", token, sess, err, auth.ErrTooManyAttempts)
}

// AC-03-9: a code is expired when the clock is not before otp.expires_at: at
// T + 10m exactly and later the right code is ErrCodeExpired and nothing
// changes; one second earlier it succeeds.
func TestVerifyCodeRejectsACodePastItsTTL(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()
	code := f.requestCode(t, email, email)

	// One wrong attempt, so that "attempts unchanged" is not trivially zero.
	token, sess, err := f.svc.VerifyCode(ctx, email, wrongCodes(code)[0])
	checkFailure(t, "VerifyCode with a wrong code", token, sess, err, auth.ErrInvalidCode)
	before, _ := readAuth(t, f.db, email)

	for _, late := range []time.Duration{10 * time.Minute, 10*time.Minute + time.Second, 24 * time.Hour} {
		f.clock.Set(epoch.Add(late))
		for _, attempt := range []string{code, wrongCodes(code)[0]} {
			token, sess, err := f.svc.VerifyCode(ctx, email, attempt)
			checkFailure(t, "VerifyCode at T + "+late.String(), token, sess, err, auth.ErrCodeExpired)
		}
	}
	after, doc := readAuth(t, f.db, email)
	if after != before {
		t.Errorf("VerifyCode on an expired code changed users.auth from\n%s\nto\n%s", before, after)
	}
	if doc.OTP == nil || doc.OTP.Attempts != 1 {
		t.Errorf("the otp is %+v after expired attempts, want attempts 1 as before", doc.OTP)
	}

	f.clock.Set(epoch.Add(10*time.Minute - time.Second))
	token, sess, err = f.svc.VerifyCode(ctx, email, code)
	if err != nil {
		t.Fatalf("VerifyCode at T + 10m - 1s returned the error %v, want nil", err)
	}
	if want := epoch.Add(10*time.Minute - time.Second + 720*time.Hour); !sess.ExpiresAt.Equal(want) {
		t.Errorf("Session.ExpiresAt = %v, want %v: the clock of the verification plus 720h", sess.ExpiresAt, want)
	}
	checkSession(t, f.svc, "the token", token, sess)
}

// AC-03-9: CodeTTL is configurable, and expiry is decided before the attempt
// count: an exhausted code that has expired is ErrCodeExpired.
func TestVerifyCodeChecksExpiryBeforeTheAttemptCount(t *testing.T) {
	f := newFixture(t, auth.Config{CodeTTL: time.Minute, MaxAttempts: 2})
	ctx := t.Context()
	code := f.requestCode(t, email, email)
	if _, doc := readAuth(t, f.db, email); doc.OTP == nil || doc.OTP.ExpiresAt != stamp(epoch.Add(time.Minute)) {
		t.Fatalf("the otp is %+v, want expires_at %s: the clock plus CodeTTL", doc.OTP, stamp(epoch.Add(time.Minute)))
	}

	for range 2 {
		token, sess, err := f.svc.VerifyCode(ctx, email, wrongCodes(code)[0])
		checkFailure(t, "VerifyCode with a wrong code", token, sess, err, auth.ErrInvalidCode)
	}
	token, sess, err := f.svc.VerifyCode(ctx, email, code)
	checkFailure(t, "the right code on an exhausted code", token, sess, err, auth.ErrTooManyAttempts)

	f.clock.Set(epoch.Add(time.Minute))
	token, sess, err = f.svc.VerifyCode(ctx, email, code)
	checkFailure(t, "the right code on an exhausted and expired code", token, sess, err, auth.ErrCodeExpired)
	if errors.Is(err, auth.ErrTooManyAttempts) {
		t.Error("an expired code is reported as ErrTooManyAttempts, want ErrCodeExpired only")
	}
}

// AC-03-17: of eight concurrent VerifyCode calls with the right code exactly
// one succeeds; the seven others are ErrInvalidCode; one session exists.
func TestVerifyCodeConcurrentCallsSucceedExactlyOnce(t *testing.T) {
	const callers = 8
	f := newFixture(t, auth.Config{MaxAttempts: 100})
	ctx := t.Context()
	code := f.requestCode(t, email, email)

	type result struct {
		token string
		sess  auth.Session
		err   error
	}
	results := make([]result, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			<-start
			token, sess, err := f.svc.VerifyCode(ctx, email, code)
			results[i] = result{token, sess, err}
		})
	}
	close(start)
	wg.Wait()

	succeeded := 0
	for _, r := range results {
		if r.err == nil {
			succeeded++
			checkSession(t, f.svc, "the token of the one success", r.token, r.sess)
			continue
		}
		checkFailure(t, "a concurrent VerifyCode that lost", r.token, r.sess, r.err, auth.ErrInvalidCode)
	}
	if succeeded != 1 {
		t.Errorf("%d of %d concurrent VerifyCode calls with the right code succeeded, want exactly 1", succeeded, callers)
	}
	text, doc := readAuth(t, f.db, email)
	if len(doc.Sessions) != 1 || hasMember(t, text, "otp") {
		t.Errorf("users.auth after the concurrent verifications is %s, want one session and no otp", text)
	}
}

// switchReader reads from crypto/rand until fail is set, and then fails with
// errRand. How many bytes a Service reads is not part of the contract, so the
// test switches the source between two calls instead of counting bytes.
type switchReader struct {
	mu   sync.Mutex
	fail bool
}

func (r *switchReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return 0, errRand
	}
	return rand.Read(p)
}

func (r *switchReader) setFail(fail bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail = fail
}

// AC-03-17: when the random source fails while VerifyCode makes the session
// secret, the call returns an error wrapping the reader's error with an empty
// token and the zero Session, and the code is still pending: a later call
// through a working service on the same database succeeds.
func TestVerifyCodeKeepsTheCodePendingWhenRandFails(t *testing.T) {
	source := &switchReader{}
	f := newFixture(t, auth.Config{Rand: source})
	ctx := t.Context()
	code := f.requestCode(t, email, email)
	before, _ := readAuth(t, f.db, email)

	source.setFail(true)
	token, sess, err := f.svc.VerifyCode(ctx, email, code)
	checkFailure(t, "VerifyCode with a failing random source", token, sess, err, errRand)
	for _, sentinel := range []error{auth.ErrInvalidCode, auth.ErrCodeExpired, auth.ErrTooManyAttempts} {
		if errors.Is(err, sentinel) {
			t.Errorf("the error of a failing random source is %v, want none of the sentinels of a refused code", sentinel)
		}
	}
	after, doc := readAuth(t, f.db, email)
	if doc.OTP == nil || len(doc.Sessions) != 0 {
		t.Fatalf("users.auth after the failed verification is %s, want the code still pending and no session", after)
	}
	if doc.OTP.Hash != sha256Hex([]byte(code)) || doc.OTP.Attempts != 0 {
		t.Errorf("users.auth changed from\n%s\nto\n%s\nwant the pending code untouched", before, after)
	}

	working := f.service(auth.Config{})
	token, sess, err = working.VerifyCode(ctx, email, code)
	if err != nil {
		t.Fatalf("VerifyCode through a working service returned the error %v, want nil: the code was still pending", err)
	}
	checkSession(t, working, "the token", token, sess)
}

// AC-03-17: when the random source fails, RequestCode returns an error
// wrapping the reader's error, creates no user and sends nothing.
func TestRequestCodeFailsWhenRandFails(t *testing.T) {
	sender := &countingSender{}
	f := newFixture(t, auth.Config{})
	svc := auth.New(f.db, sender, auth.Config{Now: f.clock.Now, Rand: iotest.ErrReader(errRand)})

	err := svc.RequestCode(t.Context(), email)
	if !errors.Is(err, errRand) {
		t.Errorf("RequestCode with a failing random source returned %v, want an error wrapping the reader's", err)
	}
	if n := countUsers(t, f.db); n != 0 {
		t.Errorf("users has %d rows after the failed RequestCode, want 0: it writes nothing", n)
	}
	if calls := sender.Calls(); len(calls) != 0 {
		t.Errorf("the sender was called %d times after the failed RequestCode, want 0", len(calls))
	}

	// The same failure for a user that exists leaves the pending code as it is.
	code := f.requestCode(t, email, email)
	before, _ := readAuth(t, f.db, email)
	if err := svc.RequestCode(t.Context(), email); !errors.Is(err, errRand) {
		t.Errorf("RequestCode with a failing random source returned %v, want an error wrapping the reader's", err)
	}
	if after, _ := readAuth(t, f.db, email); after != before {
		t.Errorf("the failed RequestCode changed users.auth from\n%s\nto\n%s", before, after)
	}
	if len(sender.Calls()) != 0 {
		t.Error("the sender was called by a RequestCode whose random source failed")
	}
	if _, _, err := f.svc.VerifyCode(t.Context(), email, code); err != nil {
		t.Errorf("the code that was pending before the failed RequestCode returned %v, want nil", err)
	}
}
