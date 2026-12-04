package auth_test

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"uuid"

	"marigold/internal/auth"
)

// secretText returns the 43 characters of a session secret made of 32 bytes
// that all hold fill.
func secretText(fill byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = fill
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// AC-03-10: users.auth never holds the code or the session secret in clear,
// nor the token: before the verification otp.hash is the SHA-256 of the code,
// afterwards the session's hash is that of the 32 secret bytes, and the text
// of the document holds neither the code, nor the 43 characters of the
// secret, nor the token, nor the secret in hexadecimal or standard base64.
func TestIdentityDocumentHoldsHashesOnly(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()
	code := f.requestCode(t, email, email)
	standalone := regexp.MustCompile(`(^|[^0-9])` + regexp.QuoteMeta(code) + `([^0-9]|$)`)

	pending, doc := readAuth(t, f.db, email)
	if doc.OTP == nil || doc.OTP.Hash != sha256Hex([]byte(code)) {
		t.Fatalf("the otp of users.auth is %+v, want the SHA-256 of the delivered code as its hash", doc.OTP)
	}
	if standalone.MatchString(pending) {
		t.Errorf("users.auth holds the code in clear while it is pending:\n%s", pending)
	}

	token, _, err := f.svc.VerifyCode(ctx, email, code)
	if err != nil {
		t.Fatalf("VerifyCode returned the error %v, want nil", err)
	}
	_, secret := splitToken(t, token)
	secret43 := token[len(token)-43:]

	text, doc := readAuth(t, f.db, email)
	if len(doc.Sessions) != 1 || doc.Sessions[0].Hash != sha256Hex(secret) {
		t.Fatalf("users.auth holds the sessions %+v, want one whose hash is the SHA-256 of the secret bytes", doc.Sessions)
	}
	if standalone.MatchString(text) {
		t.Errorf("users.auth holds the code in clear after the verification:\n%s", text)
	}
	forbidden := map[string]string{
		"the token":                          token,
		"the 43 characters of the secret":    secret43,
		"the secret in standard base64":      base64.StdEncoding.EncodeToString(secret),
		"the secret in unpadded base64":      base64.RawStdEncoding.EncodeToString(secret),
		"the secret in hexadecimal":          strings.ToLower(hexOf(secret)),
		"the secret in upper-case hex":       strings.ToUpper(hexOf(secret)),
		"the SHA-256 of the code (consumed)": sha256Hex([]byte(code)),
	}
	for what, value := range forbidden {
		if strings.Contains(text, value) {
			t.Errorf("users.auth holds %s:\n%s", what, text)
		}
	}
}

// hexOf returns b in lower-case hexadecimal.
func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// AC-03-10: Revoke removes the session its token names and nothing else:
// that token is ErrUnauthenticated afterwards, a second session of the user
// still authenticates, and a pending code still verifies.
func TestRevokeEndsOnlyTheNamedSession(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()
	first, firstSess := f.signIn(t, email, email)
	f.clock.Advance(time.Second)
	second, secondSess := f.signIn(t, email, email)
	f.clock.Advance(time.Second)
	pendingCode := f.requestCode(t, email, email)

	_, before := readAuth(t, f.db, email)
	if len(before.Sessions) != 2 || before.OTP == nil {
		t.Fatalf("users.auth before Revoke is %+v, want two sessions and a pending code", before)
	}
	checkSession(t, f.svc, "the first token before Revoke", first, firstSess)

	if err := f.svc.Revoke(ctx, first); err != nil {
		t.Fatalf("Revoke returned the error %v, want nil", err)
	}
	checkUnauthenticated(t, f.svc, "the revoked token", first)
	checkSession(t, f.svc, "the other token of the user", second, secondSess)

	_, after := readAuth(t, f.db, email)
	if len(after.Sessions) != 1 || after.Sessions[0] != before.Sessions[1] {
		t.Errorf("users.auth holds the sessions %+v after Revoke, want only %+v", after.Sessions, before.Sessions[1])
	}
	if after.OTP == nil || *after.OTP != *before.OTP {
		t.Errorf("Revoke changed the pending code from %+v to %+v", before.OTP, after.OTP)
	}

	// Revoking again is not an error and changes nothing.
	if err := f.svc.Revoke(ctx, first); err != nil {
		t.Errorf("the second Revoke of a token returned the error %v, want nil", err)
	}
	checkSession(t, f.svc, "the other token after the second Revoke", second, secondSess)

	if _, _, err := f.svc.VerifyCode(ctx, email, pendingCode); err != nil {
		t.Errorf("the code that was pending during Revoke returned %v, want nil", err)
	}
}

// AC-03-10: a session is expired when the clock is not before its
// expires_at: at ExpiresAt exactly Authenticate returns ErrUnauthenticated,
// one second earlier it accepts the token. Authenticate never writes: the
// document is unchanged and expiry does not slide.
func TestAuthenticateRejectsAnExpiredSessionWithoutWriting(t *testing.T) {
	f := newFixture(t, auth.Config{})
	token, sess := f.signIn(t, email, email)
	before, _ := readAuth(t, f.db, email)

	f.clock.Set(sess.ExpiresAt.Add(-time.Second))
	checkSession(t, f.svc, "the token one second before its expiry", token, sess)

	f.clock.Set(sess.ExpiresAt)
	checkUnauthenticated(t, f.svc, "the token at its expiry", token)

	f.clock.Set(sess.ExpiresAt.Add(time.Hour))
	checkUnauthenticated(t, f.svc, "the token an hour after its expiry", token)

	// Using the session did not extend it, and nothing was written.
	f.clock.Set(sess.ExpiresAt.Add(-time.Second))
	checkSession(t, f.svc, "the token one second before its expiry, again", token, sess)
	if after, _ := readAuth(t, f.db, email); after != before {
		t.Errorf("Authenticate changed users.auth from\n%s\nto\n%s", before, after)
	}
}

// AC-03-10: SessionTTL is configurable: the session expires that long after
// the clock of the verification.
func TestVerifyCodeUsesTheConfiguredSessionTTL(t *testing.T) {
	f := newFixture(t, auth.Config{SessionTTL: 90 * time.Minute})
	token, sess := f.signIn(t, phoneRaw, phone)
	if want := epoch.Add(90 * time.Minute); !sess.ExpiresAt.Equal(want) {
		t.Errorf("Session.ExpiresAt = %v, want %v: the clock plus SessionTTL", sess.ExpiresAt, want)
	}
	f.clock.Set(epoch.Add(90*time.Minute - time.Second))
	checkSession(t, f.svc, "the token before its expiry", token, sess)
	f.clock.Set(epoch.Add(90 * time.Minute))
	checkUnauthenticated(t, f.svc, "the token at its expiry", token)
}

// AC-03-10: with the default MaxSessions of 5, six sign-ins of one contact a
// second apart leave five sessions, oldest first: the first token is
// ErrUnauthenticated and the other five authenticate.
func TestVerifyCodeEvictsTheOldestSessionBeyondMaxSessions(t *testing.T) {
	f := newFixture(t, auth.Config{})
	var tokens []string
	var sessions []auth.Session
	for range 6 {
		token, sess := f.signIn(t, email, email)
		tokens = append(tokens, token)
		sessions = append(sessions, sess)
		f.clock.Advance(time.Second)
	}

	checkUnauthenticated(t, f.svc, "the token of the first of six sign-ins", tokens[0])
	for i := 1; i < 6; i++ {
		checkSession(t, f.svc, "the token of a later sign-in", tokens[i], sessions[i])
	}

	_, doc := readAuth(t, f.db, email)
	if len(doc.Sessions) != 5 {
		t.Fatalf("users.auth holds %d sessions after six sign-ins, want 5", len(doc.Sessions))
	}
	for i, s := range doc.Sessions {
		_, secret := splitToken(t, tokens[i+1])
		if s.Hash != sha256Hex(secret) {
			t.Errorf("sessions[%d] is not the session of sign-in %d: the list must be in order of creation, oldest first", i, i+2)
		}
		if want := stamp(epoch.Add(time.Duration(i+1) * time.Second)); s.CreatedAt != want {
			t.Errorf("sessions[%d].created_at = %q, want %q", i, s.CreatedAt, want)
		}
	}
	if n := countUsers(t, f.db); n != 1 {
		t.Errorf("users has %d rows after six sign-ins of one contact, want 1", n)
	}
}

// AC-03-10: MaxSessions is configurable: with 2, the third sign-in evicts the
// first session.
func TestVerifyCodeUsesTheConfiguredMaxSessions(t *testing.T) {
	f := newFixture(t, auth.Config{MaxSessions: 2})
	first, _ := f.signIn(t, email, email)
	f.clock.Advance(time.Second)
	second, secondSess := f.signIn(t, email, email)
	f.clock.Advance(time.Second)
	third, thirdSess := f.signIn(t, email, email)

	checkUnauthenticated(t, f.svc, "the token of the first of three sign-ins", first)
	checkSession(t, f.svc, "the second token", second, secondSess)
	checkSession(t, f.svc, "the third token", third, thirdSess)
	if _, doc := readAuth(t, f.db, email); len(doc.Sessions) != 2 {
		t.Errorf("users.auth holds %d sessions, want 2", len(doc.Sessions))
	}
}

// AC-03-10: a session whose expires_at is not after the clock is dropped by
// the next successful verification.
func TestVerifyCodeDropsExpiredSessions(t *testing.T) {
	f := newFixture(t, auth.Config{SessionTTL: time.Hour})
	old, _ := f.signIn(t, email, email)
	f.clock.Set(epoch.Add(30 * time.Minute))
	kept, keptSess := f.signIn(t, email, email)
	if _, doc := readAuth(t, f.db, email); len(doc.Sessions) != 2 {
		t.Fatalf("users.auth holds %d sessions after two sign-ins, want 2", len(doc.Sessions))
	}

	// At T + 1h the first session's expires_at is not after the clock.
	f.clock.Set(epoch.Add(time.Hour))
	fresh, freshSess := f.signIn(t, email, email)

	_, doc := readAuth(t, f.db, email)
	if len(doc.Sessions) != 2 {
		t.Fatalf("users.auth holds %d sessions, want 2: the expired one is dropped, the live one kept, the new one appended", len(doc.Sessions))
	}
	_, keptSecret := splitToken(t, kept)
	_, freshSecret := splitToken(t, fresh)
	if doc.Sessions[0].Hash != sha256Hex(keptSecret) || doc.Sessions[1].Hash != sha256Hex(freshSecret) {
		t.Errorf("users.auth holds the sessions %+v, want the live one and then the new one", doc.Sessions)
	}
	checkUnauthenticated(t, f.svc, "the expired token", old)
	checkSession(t, f.svc, "the live token", kept, keptSess)
	checkSession(t, f.svc, "the new token", fresh, freshSess)
}

// AC-03-10: instants in users.auth are truncated to whole seconds, and the
// Session carries the stored, truncated expiry.
func TestVerifyCodeTruncatesInstantsToWholeSeconds(t *testing.T) {
	f := newFixture(t, auth.Config{})
	f.clock.Set(epoch.Add(700 * time.Millisecond))
	code := f.requestCode(t, email, email)
	if _, doc := readAuth(t, f.db, email); doc.OTP == nil || doc.OTP.ExpiresAt != "2027-01-01T12:10:00Z" {
		t.Errorf("the otp is %+v, want expires_at 2027-01-01T12:10:00Z", doc.OTP)
	}
	token, sess, err := f.svc.VerifyCode(t.Context(), email, code)
	if err != nil {
		t.Fatalf("VerifyCode returned the error %v, want nil", err)
	}
	if want := epoch.Add(720 * time.Hour); !sess.ExpiresAt.Equal(want) {
		t.Errorf("Session.ExpiresAt = %v, want %v: truncated to the second", sess.ExpiresAt, want)
	}
	_, doc := readAuth(t, f.db, email)
	if len(doc.Sessions) != 1 || doc.Sessions[0].ExpiresAt != "2027-01-31T12:00:00Z" || doc.Sessions[0].CreatedAt != "2027-01-01T12:00:00Z" {
		t.Errorf("users.auth holds the sessions %+v, want one from 2027-01-01T12:00:00Z to 2027-01-31T12:00:00Z", doc.Sessions)
	}
	checkSession(t, f.svc, "the token", token, sess)
}

// malformedTokens returns strings that are not well-formed tokens. id is the
// canonical text of a UUID.
func malformedTokens(id string) map[string]string {
	secret := secretText(7)
	return map[string]string{
		"the empty string":                    "",
		"a word":                              "abc",
		"a user id without a dot":             id,
		"a user id and a dot":                 id + ".",
		"a short secret":                      id + ".short",
		"a secret of 42 characters":           id + "." + secret[:42],
		"a secret of 44 characters":           id + "." + secret + "A",
		"a padded secret":                     id + "." + secret + "=",
		"a secret with a character of no use": id + "." + secret[:42] + "!",
		"a secret in the standard alphabet":   id + "." + strings.Repeat("+", 43),
		"an upper-case user id":               strings.ToUpper(id) + "." + secret,
		"a user id without hyphens":           strings.ReplaceAll(id, "-", "") + "." + secret,
		"a user id in braces":                 "{" + id + "}." + secret,
		"not a user id":                       "not-a-uuid." + secret,
		"36 characters that are no UUID":      strings.Repeat("z", 36) + "." + secret,
		"a secret only":                       "." + secret,
		"two dots":                            id + ".." + secret,
		"a space at the end":                  id + "." + secret + " ",
		"a space at the start":                " " + id + "." + secret,
		"a third part":                        id + "." + secret + "." + secret,
	}
}

// AC-03-18: Authenticate returns ErrUnauthenticated for a malformed token
// without a database query: it does so on a pool that is closed. On the same
// pool a well-formed token fails with an error that is not
// ErrUnauthenticated.
func TestAuthenticateRejectsMalformedTokensWithoutAQuery(t *testing.T) {
	f := newFixture(t, auth.Config{})
	token, _ := f.signIn(t, email, email)
	id, _ := splitToken(t, token)
	svc := auth.New(closedPool(t, f.db), f.rec, auth.Config{Now: f.clock.Now})

	for name, malformed := range malformedTokens(id) {
		t.Run(name, func(t *testing.T) {
			checkUnauthenticated(t, svc, "a malformed token on a closed pool", malformed)
		})
	}

	t.Run("a well-formed token needs the database", func(t *testing.T) {
		for what, wellFormed := range map[string]string{
			"the token of a live session":          token,
			"a well-formed token of the same user": id + "." + secretText(7),
			"a well-formed token of no user":       uuid.NewV7().String() + "." + secretText(9),
		} {
			sess, err := svc.Authenticate(t.Context(), wellFormed)
			if err == nil {
				t.Errorf("Authenticate(%s) on a closed pool returned a nil error", what)
			}
			if errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("Authenticate(%s) on a closed pool returned %v: a database failure must not be ErrUnauthenticated", what, err)
			}
			if sess != (auth.Session{}) {
				t.Errorf("Authenticate(%s) on a closed pool returned the session %+v next to its error", what, sess)
			}
		}
	})
}

// AC-03-18: on a live pool Authenticate returns ErrUnauthenticated for a
// well-formed token of an unknown user and for one with a wrong secret for a
// real user. Revoke of each of these, and of malformed tokens, returns nil
// and leaves the document and the live session unchanged.
func TestRevokeOfATokenThatNamesNoSessionChangesNothing(t *testing.T) {
	f := newFixture(t, auth.Config{})
	ctx := t.Context()
	token, sess := f.signIn(t, email, email)
	id, secret := splitToken(t, token)
	f.requestCode(t, email, email) // a pending code, to see that it stays
	before, _ := readAuth(t, f.db, email)

	flipped := make([]byte, len(secret))
	copy(flipped, secret)
	flipped[0] ^= 0x80
	wellFormed := map[string]string{
		"a token of an unknown user":                      uuid.NewV7().String() + "." + secretText(7),
		"the secret of a real session for another user":   uuid.NewV7().String() + "." + token[37:],
		"a wrong secret for a real user":                  id + "." + secretText(7),
		"a secret that differs in one bit from a session": id + "." + base64.RawURLEncoding.EncodeToString(flipped),
	}
	for what, tok := range wellFormed {
		checkUnauthenticated(t, f.svc, what, tok)
	}
	for what, tok := range malformedTokens(id) {
		checkUnauthenticated(t, f.svc, what, tok)
	}

	for what, tok := range wellFormed {
		if err := f.svc.Revoke(ctx, tok); err != nil {
			t.Errorf("Revoke(%s) returned the error %v, want nil", what, err)
		}
	}
	for what, tok := range malformedTokens(id) {
		if err := f.svc.Revoke(ctx, tok); err != nil {
			t.Errorf("Revoke(%s) returned the error %v, want nil", what, err)
		}
	}

	if after, _ := readAuth(t, f.db, email); after != before {
		t.Errorf("Revoke of tokens that name no session changed users.auth from\n%s\nto\n%s", before, after)
	}
	if n := countUsers(t, f.db); n != 1 {
		t.Errorf("users has %d rows after the Revokes, want 1", n)
	}
	checkSession(t, f.svc, "the live token after the Revokes", token, sess)
}
