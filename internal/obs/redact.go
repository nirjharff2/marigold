package obs

import "log/slog"

// Secret is a string that must never be printed or logged: a DSN, a key, a token.
type Secret string

// String returns "[redacted]" for every value, the empty one included.
func (Secret) String() string {
	panic("harness:stub phase-00")
}

// LogValue returns slog.StringValue("[redacted]") for every value, so a Secret
// logged as an attribute is redacted under any key.
func (Secret) LogValue() slog.Value {
	panic("harness:stub phase-00")
}

// Reveal returns the secret itself. It is the only way to read it.
func (s Secret) Reveal() string {
	panic("harness:stub phase-00")
}

// NewRedactor wraps next in a handler that replaces the value of every attribute
// whose key is on the deny list with "[redacted]", at any group depth and
// case-insensitively. denyKeys extend the built-in list.
//
// The built-in list is authorization, cookie, set-cookie, password, token,
// secret, api_key, otp, code, dsn, value, fact_value and contact. A key matches
// as a whole, never as a substring. Attributes added with WithAttrs, attributes
// under WithGroup and groups produced by a slog.LogValuer are covered. Other
// attributes and the record given to Handle are left unchanged.
func NewRedactor(next slog.Handler, denyKeys ...string) slog.Handler {
	panic("harness:stub phase-00")
}
