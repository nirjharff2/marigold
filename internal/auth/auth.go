// Package auth is Marigold's identity: one-time codes sent to a phone number or
// an email address, and server-side sessions kept in users.auth.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"uuid"

	"marigold/internal/auth/otp"
	"marigold/internal/store"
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
type Service struct {
	db     *sql.DB
	sender otp.Sender
	cfg    Config // every field holds its value or its default
}

// New returns a Service on db that delivers codes through sender, with cfg whose
// zero fields take their defaults. It performs no I/O.
func New(db *sql.DB, sender otp.Sender, cfg Config) *Service {
	if cfg.CodeTTL <= 0 {
		cfg.CodeTTL = 10 * time.Minute
	}
	if cfg.CodeLength <= 0 {
		cfg.CodeLength = 6
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 5
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 720 * time.Hour
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 5
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	return &Service{db: db, sender: sender, cfg: cfg}
}

// The statements of the package. users.auth is read and written as a whole;
// every read that precedes a write locks the row.
const (
	// A contact that has a user already inserts nothing. Under a concurrent
	// first request the statement waits for the other transaction, so the
	// row is there for the SELECT that follows.
	insertUser              = `INSERT INTO users (id, contact) VALUES ($1, $2) ON CONFLICT (contact) DO NOTHING`
	lockUserByContact       = `SELECT id, auth FROM users WHERE contact = $1 FOR UPDATE`
	lockIdentityByID        = `SELECT auth FROM users WHERE id = $1 FOR UPDATE`
	selectIdentityByID      = `SELECT auth FROM users WHERE id = $1`
	updateIdentity          = `UPDATE users SET auth = $2 WHERE id = $1`
	stampLayout             = "2006-01-02T15:04:05Z"
	secretLen               = 32
	tokenIDLen              = 36
	tokenLen                = tokenIDLen + 1 + 43
	maxEmailLen             = 254
	rejectionLimit     byte = 250 // the bytes below it map evenly onto ten digits
)

// identity is the document of users.auth.
type identity struct {
	OTP      *pendingCode    `json:"otp,omitzero"`
	Sessions []sessionRecord `json:"sessions,omitzero"` // in order of creation, oldest first
}

// pendingCode is the one-time code a user may still verify.
type pendingCode struct {
	Hash      string `json:"hash"` // SHA-256 of the code, in hexadecimal
	ExpiresAt string `json:"expires_at"`
	Attempts  int    `json:"attempts"` // wrong codes so far
}

// sessionRecord is one server-side session.
type sessionRecord struct {
	Hash      string `json:"hash"` // SHA-256 of the session secret, in hexadecimal
	ExpiresAt string `json:"expires_at"`
	CreatedAt string `json:"created_at"`
}

// errCorrupt reports a users.auth that is not an identity document.
var errCorrupt = errors.New("auth: users.auth is not an identity document")

// stamp formats an instant as users.auth holds it: UTC, whole seconds.
func stamp(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(stampLayout)
}

// parseStamp reads an instant of users.auth.
func parseStamp(s string) (time.Time, error) {
	t, err := time.Parse(stampLayout, s)
	if err != nil {
		// The error of time.Parse quotes the stored text; the sentinel says enough.
		return time.Time{}, errCorrupt
	}
	return t, nil
}

// hashHex returns the SHA-256 of b as 64 lower-case hexadecimal digits.
func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// sameHash compares two hashes in constant time.
func sameHash(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// decodeIdentity decodes the value of users.auth.
func decodeIdentity(raw []byte) (identity, error) {
	var doc identity
	if err := json.Unmarshal(raw, &doc); err != nil {
		// The decoder's error may quote the document.
		return identity{}, errCorrupt
	}
	return doc, nil
}

// writeIdentity stores doc as users.auth of the user id.
func writeIdentity(ctx context.Context, tx *sql.Tx, id uuid.UUID, doc identity) error {
	raw, err := json.Marshal(doc, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("auth: encode the identity document: %w", err)
	}
	if _, err := tx.ExecContext(ctx, updateIdentity, id, string(raw)); err != nil {
		return fmt.Errorf("auth: update users.auth: %w", err)
	}
	return nil
}

// RequestCode normalises contact, creates the user on first contact, stores the
// hash of a new code that replaces a pending one, and sends the code through the
// Sender. It behaves the same for a known and an unknown contact. It is
// ErrInvalidContact for a contact that does not normalise and wraps ErrDelivery
// and the Sender's error when the Sender fails.
func (s *Service) RequestCode(ctx context.Context, contact string) error {
	contact, err := NormalizeContact(contact)
	if err != nil {
		return err
	}
	code, err := s.newCode()
	if err != nil {
		return err
	}
	pending := &pendingCode{Hash: hashHex([]byte(code)), ExpiresAt: stamp(s.cfg.Now().Add(s.cfg.CodeTTL))}

	err = store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, insertUser, uuid.NewV7(), contact); err != nil {
			return fmt.Errorf("auth: insert the user: %w", err)
		}
		var (
			id  uuid.UUID
			raw []byte
		)
		if err := tx.QueryRowContext(ctx, lockUserByContact, contact).Scan(&id, &raw); err != nil {
			return fmt.Errorf("auth: lock the user: %w", err)
		}
		doc, err := decodeIdentity(raw)
		if err != nil {
			return err
		}
		doc.OTP = pending
		return writeIdentity(ctx, tx, id, doc)
	})
	if err != nil {
		return err
	}

	if err := s.sender.Send(ctx, contact, code); err != nil {
		return fmt.Errorf("%w: %w", ErrDelivery, err)
	}
	return nil
}

// newCode reads CodeLength decimal digits from the random source. A byte that
// would favour some digits is thrown away.
func (s *Service) newCode() (string, error) {
	code := make([]byte, 0, s.cfg.CodeLength)
	buf := make([]byte, s.cfg.CodeLength)
	for len(code) < s.cfg.CodeLength {
		if _, err := io.ReadFull(s.cfg.Rand, buf); err != nil {
			return "", fmt.Errorf("auth: read random bytes: %w", err)
		}
		for _, b := range buf {
			if b < rejectionLimit && len(code) < s.cfg.CodeLength {
				code = append(code, '0'+b%10)
			}
		}
	}
	return string(code), nil
}

// VerifyCode checks code against the pending code of contact. On success it
// consumes the code, opens a session, evicting the oldest beyond MaxSessions,
// and returns its token, "<user id>.<base64url of 32 random bytes>". Otherwise
// it is ErrInvalidContact, ErrCodeExpired, ErrTooManyAttempts or ErrInvalidCode,
// checked in that order, with an empty token and a zero Session; a wrong code
// counts as an attempt.
func (s *Service) VerifyCode(ctx context.Context, contact, code string) (token string, sess Session, err error) {
	contact, err = NormalizeContact(contact)
	if err != nil {
		return "", Session{}, err
	}
	// A refusal is not a failure of the transaction: the attempt it counted
	// must commit.
	var refusal error
	err = store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		token, sess, refusal = "", Session{}, nil
		var (
			id  uuid.UUID
			raw []byte
		)
		switch err := tx.QueryRowContext(ctx, lockUserByContact, contact).Scan(&id, &raw); {
		case errors.Is(err, sql.ErrNoRows):
			refusal = ErrInvalidCode
			return nil
		case err != nil:
			return fmt.Errorf("auth: lock the user: %w", err)
		}
		doc, err := decodeIdentity(raw)
		if err != nil {
			return err
		}
		if doc.OTP == nil {
			refusal = ErrInvalidCode
			return nil
		}
		expires, err := parseStamp(doc.OTP.ExpiresAt)
		if err != nil {
			return err
		}
		now := s.cfg.Now()
		switch {
		case !now.Before(expires):
			refusal = ErrCodeExpired
			return nil
		case doc.OTP.Attempts >= s.cfg.MaxAttempts:
			refusal = ErrTooManyAttempts
			return nil
		case !sameHash(hashHex([]byte(code)), doc.OTP.Hash):
			refusal = ErrInvalidCode
			doc.OTP.Attempts++
			return writeIdentity(ctx, tx, id, doc)
		}

		secret := make([]byte, secretLen)
		if _, err := io.ReadFull(s.cfg.Rand, secret); err != nil {
			return fmt.Errorf("auth: read random bytes: %w", err)
		}
		live, err := liveSessions(doc.Sessions, now)
		if err != nil {
			return err
		}
		opened := sessionRecord{Hash: hashHex(secret), ExpiresAt: stamp(now.Add(s.cfg.SessionTTL)), CreatedAt: stamp(now)}
		live = append(live, opened)
		if over := len(live) - s.cfg.MaxSessions; over > 0 {
			live = live[over:]
		}
		doc.OTP, doc.Sessions = nil, live
		if err := writeIdentity(ctx, tx, id, doc); err != nil {
			return err
		}
		until, err := parseStamp(opened.ExpiresAt)
		if err != nil {
			return err
		}
		token = id.String() + "." + base64.RawURLEncoding.EncodeToString(secret)
		sess = Session{UserID: id, ExpiresAt: until}
		return nil
	})
	if err == nil {
		err = refusal
	}
	if err != nil {
		return "", Session{}, err
	}
	return token, sess, nil
}

// liveSessions returns the sessions whose expires_at is after now, in their order.
func liveSessions(sessions []sessionRecord, now time.Time) ([]sessionRecord, error) {
	live := make([]sessionRecord, 0, len(sessions)+1)
	for _, rec := range sessions {
		expires, err := parseStamp(rec.ExpiresAt)
		if err != nil {
			return nil, err
		}
		if expires.After(now) {
			live = append(live, rec)
		}
	}
	return live, nil
}

// removeSession returns sessions without those whose hash is hash, and whether
// there was one.
func removeSession(sessions []sessionRecord, hash string) ([]sessionRecord, bool) {
	kept := slices.Clone(sessions)
	kept = slices.DeleteFunc(kept, func(rec sessionRecord) bool { return sameHash(rec.Hash, hash) })
	return kept, len(kept) != len(sessions)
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

// The two canonical forms of a contact.
var (
	emailForm = regexp.MustCompile(`^[a-z0-9.!#$%&'*+/=?^_{|}~-]{1,64}@[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	phoneForm = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
)

// phoneFiller removes what a person writes between the digits of a number.
var phoneFiller = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "")

// NormalizeContact returns the canonical form of a contact: a lower-cased email
// address, or an E.164 phone number ("+" and 8 to 15 digits) with spaces,
// hyphens and parentheses removed. Anything else is "" and ErrInvalidContact.
func NormalizeContact(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "@") {
		// Only ASCII letters are folded: a letter of another script never
		// becomes one the form accepts.
		address := strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + ('a' - 'A')
			}
			return r
		}, s)
		if len(address) > maxEmailLen || !emailForm.MatchString(address) {
			return "", ErrInvalidContact
		}
		return address, nil
	}
	number := phoneFiller.Replace(s)
	if !phoneForm.MatchString(number) {
		return "", ErrInvalidContact
	}
	return number, nil
}
