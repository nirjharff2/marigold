package auth

import (
	"context"
	"net/http"
	"time"
	"uuid"
)

// Session is an authenticated session: who, and until when. ExpiresAt is UTC
// and a whole second.
type Session struct {
	UserID    uuid.UUID
	ExpiresAt time.Time
}

// Authenticate returns the session that token names, or ErrUnauthenticated when
// the token is malformed, unknown, revoked or expired. A malformed token is
// rejected without a database query, and a database failure is an error that is
// not ErrUnauthenticated. It writes nothing.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	panic("harness:stub phase-03")
}

// Revoke ends the session that token names, leaving the user's other sessions.
// A token that names no session, malformed ones included, is not an error and
// changes nothing.
func (s *Service) Revoke(ctx context.Context, token string) error {
	panic("harness:stub phase-03")
}

// WithSession returns a context derived from ctx that carries s.
func WithSession(ctx context.Context, s Session) context.Context {
	panic("harness:stub phase-03")
}

// SessionFrom returns the session that WithSession put in ctx and true, or the
// zero Session and false when there is none.
func SessionFrom(ctx context.Context) (Session, bool) {
	panic("harness:stub phase-03")
}

// CookieName is the name of the session cookie.
const CookieName = "mg_session"

// SetCookie adds the Set-Cookie header of the session cookie to w: the token as
// its value, Path=/, HttpOnly, SameSite=Lax, Expires=expires, and Secure when
// secure is true.
func SetCookie(w http.ResponseWriter, token string, expires time.Time, secure bool) {
	panic("harness:stub phase-03")
}

// ClearCookie adds a Set-Cookie header that deletes the session cookie: an empty
// value, Max-Age=0, and the other attributes of SetCookie.
func ClearCookie(w http.ResponseWriter, secure bool) {
	panic("harness:stub phase-03")
}

// TokenFromRequest returns the session token of r: the value of the session
// cookie when it is not empty, otherwise the token of "Authorization: Bearer
// <token>" (the scheme in any case), otherwise "".
func TokenFromRequest(r *http.Request) string {
	panic("harness:stub phase-03")
}
