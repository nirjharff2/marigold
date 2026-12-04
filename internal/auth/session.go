package auth

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"uuid"

	"marigold/internal/store"
)

// Session is an authenticated session: who, and until when. ExpiresAt is UTC
// and a whole second.
type Session struct {
	UserID    uuid.UUID
	ExpiresAt time.Time
}

// parseToken splits a well-formed token into the user id and the hash of its
// secret: 36 characters of canonical lower-case UUID, a dot, and 43 characters
// that decode to 32 bytes.
func parseToken(token string) (id uuid.UUID, hash string, ok bool) {
	if len(token) != tokenLen || token[tokenIDLen] != '.' {
		return uuid.UUID{}, "", false
	}
	id, err := uuid.Parse(token[:tokenIDLen])
	if err != nil || id.String() != token[:tokenIDLen] {
		return uuid.UUID{}, "", false
	}
	secret, err := base64.RawURLEncoding.DecodeString(token[tokenIDLen+1:])
	if err != nil || len(secret) != secretLen {
		return uuid.UUID{}, "", false
	}
	return id, hashHex(secret), true
}

// Authenticate returns the session that token names, or ErrUnauthenticated when
// the token is malformed, unknown, revoked or expired. A malformed token is
// rejected without a database query, and a database failure is an error that is
// not ErrUnauthenticated. It writes nothing.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	id, hash, ok := parseToken(token)
	if !ok {
		return Session{}, ErrUnauthenticated
	}
	var raw []byte
	switch err := s.db.QueryRowContext(ctx, selectIdentityByID, id).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
		return Session{}, ErrUnauthenticated
	case err != nil:
		return Session{}, fmt.Errorf("auth: select users.auth: %w", err)
	}
	doc, err := decodeIdentity(raw)
	if err != nil {
		return Session{}, err
	}
	// Every session is compared, so that the time taken does not tell which
	// one matched.
	var match *sessionRecord
	for i := range doc.Sessions {
		if sameHash(doc.Sessions[i].Hash, hash) {
			match = &doc.Sessions[i]
		}
	}
	if match == nil {
		return Session{}, ErrUnauthenticated
	}
	expires, err := parseStamp(match.ExpiresAt)
	if err != nil {
		return Session{}, err
	}
	if !s.cfg.Now().Before(expires) {
		return Session{}, ErrUnauthenticated
	}
	return Session{UserID: id, ExpiresAt: expires}, nil
}

// Revoke ends the session that token names, leaving the user's other sessions.
// A token that names no session, malformed ones included, is not an error and
// changes nothing.
func (s *Service) Revoke(ctx context.Context, token string) error {
	id, hash, ok := parseToken(token)
	if !ok {
		return nil
	}
	return store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		var raw []byte
		switch err := tx.QueryRowContext(ctx, lockIdentityByID, id).Scan(&raw); {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			return fmt.Errorf("auth: lock the user: %w", err)
		}
		doc, err := decodeIdentity(raw)
		if err != nil {
			return err
		}
		kept, found := removeSession(doc.Sessions, hash)
		if !found {
			return nil
		}
		doc.Sessions = kept
		return writeIdentity(ctx, tx, id, doc)
	})
}

// sessionKey is the context key of the session.
type sessionKey struct{}

// WithSession returns a context derived from ctx that carries s.
func WithSession(ctx context.Context, s Session) context.Context {
	return context.WithValue(ctx, sessionKey{}, s)
}

// SessionFrom returns the session that WithSession put in ctx and true, or the
// zero Session and false when there is none.
func SessionFrom(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(Session)
	return s, ok
}

// CookieName is the name of the session cookie.
const CookieName = "mg_session"

// SetCookie adds the Set-Cookie header of the session cookie to w: the token as
// its value, Path=/, HttpOnly, SameSite=Lax, Expires=expires, and Secure when
// secure is true.
func SetCookie(w http.ResponseWriter, token string, expires time.Time, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

// ClearCookie adds a Set-Cookie header that deletes the session cookie: an empty
// value, Max-Age=0, and the other attributes of SetCookie.
func ClearCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1, // written as Max-Age=0: delete now
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

// bearerScheme is the scheme of an Authorization header that carries a token,
// with the space that follows it.
const bearerScheme = "bearer "

// TokenFromRequest returns the session token of r: the value of the session
// cookie when it is not empty, otherwise the token of "Authorization: Bearer
// <token>" (the scheme in any case), otherwise "".
func TokenFromRequest(r *http.Request) string {
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		return c.Value
	}
	header := r.Header.Get("Authorization")
	if len(header) > len(bearerScheme) && strings.EqualFold(header[:len(bearerScheme)], bearerScheme) {
		return header[len(bearerScheme):]
	}
	return ""
}
