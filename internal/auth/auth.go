// Package auth is Marigold's identity: one-time codes sent to a phone number or
// an email address, and server-side sessions kept in users.auth.
package auth

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"time"

	"marigold/internal/auth/otp"
)

// Config configures a Service. A zero or negative number or duration and a nil
// function or reader take the default.
type Config struct {
	CodeTTL     time.Duration    // default 10m
	CodeLength  int              // default 6 digits
	MaxAttempts int              // default 5
	SessionTTL  time.Duration    // default 720h
	MaxSessions int              // default 5 per user
	Now         func() time.Time // default time.Now
	Rand        io.Reader        // default crypto/rand
}

// Service issues and verifies one-time codes and keeps server-side sessions in
// users.auth. It is safe for concurrent use. Obtain one from New.
type Service struct{}

// New returns a Service on db that delivers codes through sender, with cfg whose
// zero fields take their defaults. It performs no I/O.
func New(db *sql.DB, sender otp.Sender, cfg Config) *Service {
	panic("harness:stub phase-03")
}

// RequestCode normalises contact, creates the user on first contact, stores the
// hash of a new code that replaces a pending one, and sends the code through the
// Sender. It behaves the same for a known and an unknown contact. It is
// ErrInvalidContact for a contact that does not normalise and wraps ErrDelivery
// and the Sender's error when the Sender fails.
func (s *Service) RequestCode(ctx context.Context, contact string) error {
	panic("harness:stub phase-03")
}

// VerifyCode checks code against the pending code of contact. On success it
// consumes the code, opens a session, evicting the oldest beyond MaxSessions,
// and returns its token, "<user id>.<base64url of 32 random bytes>". Otherwise
// it is ErrInvalidContact, ErrCodeExpired, ErrTooManyAttempts or ErrInvalidCode,
// checked in that order, with an empty token and a zero Session; a wrong code
// counts as an attempt.
func (s *Service) VerifyCode(ctx context.Context, contact, code string) (token string, sess Session, err error) {
	panic("harness:stub phase-03")
}

// The sentinel errors of the package. Match them with errors.Is.
var (
	// ErrInvalidContact reports a contact that is neither an email address nor
	// an E.164 phone number.
	ErrInvalidContact = errors.New("auth: invalid contact")
	// ErrInvalidCode reports a code that does not match, or a contact without a
	// pending code.
	ErrInvalidCode = errors.New("auth: invalid code")
	// ErrCodeExpired reports a pending code that is past its TTL.
	ErrCodeExpired = errors.New("auth: code expired")
	// ErrTooManyAttempts reports a pending code that has had MaxAttempts wrong
	// attempts: no code is accepted for it any more.
	ErrTooManyAttempts = errors.New("auth: too many attempts")
	// ErrUnauthenticated reports a token that names no live session: malformed,
	// unknown, revoked or expired.
	ErrUnauthenticated = errors.New("auth: unauthenticated")
	// ErrDelivery reports that the Sender failed. The error of RequestCode wraps
	// it together with the Sender's error.
	ErrDelivery = errors.New("auth: code not delivered")
)

// NormalizeContact returns the canonical form of a contact: a lower-cased email
// address, or an E.164 phone number ("+" and 8 to 15 digits) with spaces,
// hyphens and parentheses removed. Anything else is "" and ErrInvalidContact.
func NormalizeContact(s string) (string, error) {
	panic("harness:stub phase-03")
}
