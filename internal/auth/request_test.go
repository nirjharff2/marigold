package auth_test

import (
	"errors"
	"regexp"
	"sync"
	"testing"
	"time"

	"marigold/internal/auth"
)

// AC-03-8: RequestCode with a contact that does not normalise returns
// ErrInvalidContact, writes nothing and sends nothing.
func TestRequestCodeRejectsAnInvalidContact(t *testing.T) {
	sender := &countingSender{}
	f := newFixture(t, auth.Config{})
	svc := auth.New(f.db, sender, auth.Config{Now: f.clock.Now})
	for _, contact := range []string{"", "   ", "nope", "a@b", "@b.co", "01700000000", "+0123456789", "অতিথি@example.com"} {
		if err := svc.RequestCode(t.Context(), contact); !errors.Is(err, auth.ErrInvalidContact) {
			t.Errorf("RequestCode(%q) returned the error %v, want ErrInvalidContact", contact, err)
		}
	}
	if n := countUsers(t, f.db); n != 0 {
		t.Errorf("users has %d rows after RequestCode with invalid contacts, want 0", n)
	}
	if calls := sender.Calls(); len(calls) != 0 {
		t.Errorf("the sender was called %d times for invalid contacts, want 0", len(calls))
	}
}

// AC-03-8: RequestCode calls the Sender exactly once, with the canonical
// contact and a code of exactly CodeLength decimal digits, whose hash it has
// stored.
func TestRequestCodeSendsOneCodeOfCodeLengthDigits(t *testing.T) {
	tests := []struct {
		name   string
		length int // 0 takes the default
		want   int
	}{
		{"the default length", 0, 6},
		{"a negative length takes the default", -1, 6},
		{"four digits", 4, 4},
		{"nine digits", 9, 9},
		{"eighteen digits", 18, 18},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sender := &countingSender{}
			f := newFixture(t, auth.Config{})
			svc := auth.New(f.db, sender, auth.Config{Now: f.clock.Now, CodeLength: tc.length})
			digits := regexp.MustCompile(`^[0-9]+$`)

			// Several requests, so that a code with a leading zero is likely
			// among them: its zeros are kept.
			for i := range 20 {
				if err := svc.RequestCode(t.Context(), emailRaw); err != nil {
					t.Fatalf("RequestCode returned the error %v, want nil", err)
				}
				calls := sender.Calls()
				if len(calls) != i+1 {
					t.Fatalf("the sender was called %d times after %d requests, want one call per request", len(calls), i+1)
				}
				last := calls[i]
				if last.contact != email {
					t.Errorf("the sender got the contact %q, want the canonical %q", last.contact, email)
				}
				if len(last.code) != tc.want || !digits.MatchString(last.code) {
					t.Fatalf("the sender got the code %q, want exactly %d decimal digits", last.code, tc.want)
				}
				_, doc := readAuth(t, f.db, email)
				if doc.OTP == nil || doc.OTP.Hash != sha256Hex([]byte(last.code)) {
					t.Fatalf("the otp of users.auth is %+v, want the hash of the code that was sent", doc.OTP)
				}
			}
			if n := countUsers(t, f.db); n != 1 {
				t.Errorf("users has %d rows after 20 requests of one contact, want 1", n)
			}
		})
	}
}

// AC-03-17: RequestCode behaves the same for a contact without a user row
// and for one with: it returns nil, one row exists afterwards and one Send
// was made each time. It creates the user with the default locale and
// touches no other user.
func TestRequestCodeIsTheSameForAKnownAndAnUnknownContact(t *testing.T) {
	sender := &countingSender{}
	f := newFixture(t, auth.Config{})
	svc := auth.New(f.db, sender, auth.Config{Now: f.clock.Now})
	ctx := t.Context()

	if err := svc.RequestCode(ctx, email); err != nil {
		t.Fatalf("RequestCode for an unknown contact returned %v, want nil", err)
	}
	if n, calls := countUsers(t, f.db), len(sender.Calls()); n != 1 || calls != 1 {
		t.Fatalf("after the first request there are %d users and %d sends, want 1 and 1", n, calls)
	}
	id := userID(t, f.db, email)
	var locale string
	if err := f.db.QueryRowContext(ctx, "SELECT locale FROM users WHERE contact = $1", email).Scan(&locale); err != nil {
		t.Fatalf("read the locale of the new user: %v", err)
	}
	if locale != "en" {
		t.Errorf("the new user has the locale %q, want the column default \"en\"", locale)
	}

	if err := svc.RequestCode(ctx, email); err != nil {
		t.Fatalf("RequestCode for a known contact returned %v, want nil", err)
	}
	if n, calls := countUsers(t, f.db), len(sender.Calls()); n != 1 || calls != 2 {
		t.Fatalf("after the second request there are %d users and %d sends, want 1 and 2", n, calls)
	}
	if again := userID(t, f.db, email); again != id {
		t.Errorf("the id of the user changed from %s to %s with the second request", id, again)
	}

	// Another contact is another user; the first one's document stays.
	before, _ := readAuth(t, f.db, email)
	if err := svc.RequestCode(ctx, phoneRaw); err != nil {
		t.Fatalf("RequestCode for a second contact returned %v, want nil", err)
	}
	if n := countUsers(t, f.db); n != 2 {
		t.Errorf("users has %d rows after requests of two contacts, want 2", n)
	}
	if after, _ := readAuth(t, f.db, email); after != before {
		t.Errorf("a request of another contact changed users.auth of the first from\n%s\nto\n%s", before, after)
	}
	if calls := sender.Calls(); len(calls) != 3 || calls[2].contact != phone {
		t.Errorf("the sends are %d, the last to %q, want 3 and the canonical phone number", len(calls), calls[len(calls)-1].contact)
	}
}

// AC-03-17: a new RequestCode replaces the pending code: the count of wrong
// attempts restarts at 0, the expiry is that of the new code, the sessions
// are unchanged, the earlier code no longer verifies and the new one does.
func TestRequestCodeReplacesAPendingCode(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()
	token, sess := f.signIn(t, email, email)
	_, signedIn := readAuth(t, f.db, email)

	first := f.requestCode(t, email, email)
	token2, sess2, err := f.svc.VerifyCode(ctx, email, wrongCodes(first)[0])
	checkFailure(t, "VerifyCode with a wrong code", token2, sess2, err, auth.ErrInvalidCode)
	if _, doc := readAuth(t, f.db, email); doc.OTP == nil || doc.OTP.Attempts != 1 {
		t.Fatalf("the otp is %+v after one wrong code, want attempts 1", doc.OTP)
	}

	f.clock.Set(epoch.Add(time.Minute))
	second := f.requestCode(t, email, email)
	_, doc := readAuth(t, f.db, email)
	if doc.OTP == nil {
		t.Fatal("users.auth has no otp after the second RequestCode")
	}
	if doc.OTP.Attempts != 0 {
		t.Errorf("otp.attempts = %d after the second RequestCode, want 0", doc.OTP.Attempts)
	}
	if doc.OTP.Hash != sha256Hex([]byte(second)) {
		t.Error("otp.hash is not the hash of the second code")
	}
	if want := stamp(epoch.Add(11 * time.Minute)); doc.OTP.ExpiresAt != want {
		t.Errorf("otp.expires_at = %q, want %q: the clock of the second request plus CodeTTL", doc.OTP.ExpiresAt, want)
	}
	if len(doc.Sessions) != 1 || doc.Sessions[0] != signedIn.Sessions[0] {
		t.Errorf("RequestCode changed the sessions from %+v to %+v", signedIn.Sessions, doc.Sessions)
	}
	checkSession(t, f.svc, "the token of the earlier sign-in", token, sess)

	// Two codes are equal once in a million requests; only then is the first
	// one still right.
	if first != second {
		token2, sess2, err = f.svc.VerifyCode(ctx, email, first)
		checkFailure(t, "VerifyCode with the replaced code", token2, sess2, err, auth.ErrInvalidCode)
	}
	if _, _, err := f.svc.VerifyCode(ctx, email, second); err != nil {
		t.Errorf("VerifyCode with the second code returned the error %v, want nil", err)
	}
}

// AC-03-17: a new RequestCode lifts the lock of an exhausted code and
// replaces an expired one.
func TestRequestCodeReplacesAnExhaustedAndAnExpiredCode(t *testing.T) {
	f := newFixture(t, auth.Config{MaxAttempts: 1})
	ctx := t.Context()

	code := f.requestCode(t, email, email)
	token, sess, err := f.svc.VerifyCode(ctx, email, wrongCodes(code)[0])
	checkFailure(t, "VerifyCode with a wrong code", token, sess, err, auth.ErrInvalidCode)
	token, sess, err = f.svc.VerifyCode(ctx, email, code)
	checkFailure(t, "the right code on an exhausted code", token, sess, err, auth.ErrTooManyAttempts)

	code = f.requestCode(t, email, email)
	f.clock.Set(epoch.Add(10 * time.Minute))
	token, sess, err = f.svc.VerifyCode(ctx, email, code)
	checkFailure(t, "the right code at its expiry", token, sess, err, auth.ErrCodeExpired)

	code = f.requestCode(t, email, email)
	if _, _, err := f.svc.VerifyCode(ctx, email, code); err != nil {
		t.Errorf("the code of a new request after an expired one returned %v, want nil", err)
	}
}

// AC-03-17: when the Sender fails, RequestCode returns an error that is
// ErrDelivery and wraps the Sender's error. The Sender was called once, with
// the canonical contact.
func TestRequestCodeWrapsErrDeliveryAndTheSendersError(t *testing.T) {
	sender := &countingSender{err: errBoom}
	f := newFixture(t, auth.Config{})
	svc := auth.New(f.db, sender, auth.Config{Now: f.clock.Now})

	err := svc.RequestCode(t.Context(), emailRaw)
	if !errors.Is(err, auth.ErrDelivery) {
		t.Errorf("RequestCode with a failing sender returned %v, want an error that is ErrDelivery", err)
	}
	if !errors.Is(err, errBoom) {
		t.Errorf("RequestCode with a failing sender returned %v, want an error that wraps the sender's", err)
	}
	if errors.Is(err, auth.ErrInvalidContact) {
		t.Errorf("the error of a failed delivery is ErrInvalidContact: %v", err)
	}
	calls := sender.Calls()
	if len(calls) != 1 || calls[0].contact != email {
		t.Fatalf("the sender was called %d times, want once with the canonical contact", len(calls))
	}

	// The same for a contact that has a user row by now.
	err = svc.RequestCode(t.Context(), email)
	if !errors.Is(err, auth.ErrDelivery) || !errors.Is(err, errBoom) {
		t.Errorf("RequestCode for a known contact with a failing sender returned %v, want ErrDelivery wrapping the sender's error", err)
	}
	if n := len(sender.Calls()); n != 2 {
		t.Errorf("the sender was called %d times after two requests, want 2", n)
	}
	if n := countUsers(t, f.db); n > 1 {
		t.Errorf("users has %d rows after two requests of one contact, want at most 1", n)
	}
}

// AC-03-17: eight concurrent first requests for one new contact all return
// nil and leave exactly one user, with one pending code that one of the
// eight deliveries carries.
func TestRequestCodeConcurrentFirstRequestsLeaveOneUser(t *testing.T) {
	const callers = 8
	sender := &countingSender{}
	f := newFixture(t, auth.Config{})
	svc := auth.New(f.db, sender, auth.Config{Now: f.clock.Now})
	ctx := t.Context()

	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			<-start
			errs[i] = svc.RequestCode(ctx, emailRaw)
		})
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent first request %d returned the error %v, want nil", i, err)
		}
	}
	if n := countUsers(t, f.db); n != 1 {
		t.Fatalf("users has %d rows after %d concurrent first requests of one contact, want 1", n, callers)
	}
	calls := sender.Calls()
	if len(calls) != callers {
		t.Errorf("the sender was called %d times, want once per request: %d", len(calls), callers)
	}
	_, doc := readAuth(t, f.db, email)
	if doc.OTP == nil || doc.OTP.Attempts != 0 {
		t.Fatalf("the otp after the concurrent requests is %+v, want one pending code without attempts", doc.OTP)
	}
	pending := ""
	for _, c := range calls {
		if c.contact != email {
			t.Errorf("a code was sent to %q, want the canonical contact", c.contact)
		}
		if sha256Hex([]byte(c.code)) == doc.OTP.Hash {
			pending = c.code
		}
	}
	if pending == "" {
		t.Fatal("the pending code is none of the codes that were sent")
	}
	token, sess, err := svc.VerifyCode(ctx, email, pending)
	if err != nil {
		t.Fatalf("VerifyCode with the pending code returned the error %v, want nil", err)
	}
	checkSession(t, svc, "the token", token, sess)
}
