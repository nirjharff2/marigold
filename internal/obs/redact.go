package obs

import (
	"context"
	"log/slog"
	"slices"
)

// redacted is the text written in place of a secret.
const redacted = "[redacted]"

// Secret is a string that must never be printed or logged: a DSN, a key, a token.
type Secret string

// String returns "[redacted]" for every value, the empty one included.
func (Secret) String() string {
	return redacted
}

// LogValue returns slog.StringValue("[redacted]") for every value, so a Secret
// logged as an attribute is redacted under any key.
func (Secret) LogValue() slog.Value {
	return slog.StringValue(redacted)
}

// Reveal returns the secret itself. It is the only way to read it.
func (s Secret) Reveal() string {
	return string(s)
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
	return &redactor{next: next, deny: newDenyList(denyKeys)}
}

// redactor is the handler of NewRedactor. The handlers derived from it share
// its deny list, which is never written after NewRedactor returns.
type redactor struct {
	next slog.Handler
	deny *denyList
}

func (h *redactor) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle passes r to next with its attributes redacted. A record that needs no
// change is passed on as it is. Any other is rebuilt, so that r and the
// attribute slices of its groups stay as the caller made them.
func (h *redactor) Handle(ctx context.Context, r slog.Record) error {
	var inline [8]slog.Attr // room for most records, so that they cost no allocation
	attrs, changed := inline[:0], false
	for a := range r.Attrs {
		ra, c := h.deny.attr(a)
		attrs, changed = append(attrs, ra), changed || c
	}
	if !changed {
		return h.next.Handle(ctx, r)
	}
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	out.AddAttrs(attrs...)
	return h.next.Handle(ctx, out)
}

func (h *redactor) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	attrs, _ = h.deny.attrs(attrs)
	return &redactor{next: h.next.WithAttrs(attrs), deny: h.deny}
}

// WithGroup opens the group on next. The name of the group is not matched
// against the deny list: the attributes under it are, by their own keys.
func (h *redactor) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &redactor{next: h.next.WithGroup(name), deny: h.deny}
}

// denyList is the set of attribute keys whose values are never written.
type denyList struct {
	keys    map[string]struct{} // the keys, their ASCII letters in lower case
	longest int                 // length in bytes of the longest key
}

// newDenyList returns the built-in deny list extended by extra. An empty key
// is skipped, so an attribute without a key never matches.
func newDenyList(extra []string) *denyList {
	builtin := [...]string{
		"authorization", "cookie", "set-cookie", "password", "token", "secret",
		"api_key", "otp", "code", "dsn", "value", "fact_value", "contact",
	}
	d := &denyList{keys: make(map[string]struct{}, len(builtin)+len(extra))}
	for _, keys := range [...][]string{builtin[:], extra} {
		for _, key := range keys {
			if key == "" {
				continue
			}
			d.keys[string(appendLowerASCII(nil, key))] = struct{}{}
			d.longest = max(d.longest, len(key))
		}
	}
	return d
}

// has reports whether key is on the list. Keys are compared as a whole and
// without regard to ASCII case.
func (d *denyList) has(key string) bool {
	if len(key) > d.longest {
		return false
	}
	var inline [32]byte // longer than every built-in key
	folded := appendLowerASCII(inline[:0], key)
	_, ok := d.keys[string(folded)] // a lookup by converted bytes copies nothing
	return ok
}

// appendLowerASCII appends s to dst with its ASCII upper-case letters turned
// into lower case. Every other byte is copied as it is, so a key in another
// script matches only a deny key with the same bytes.
func appendLowerASCII(dst []byte, s string) []byte {
	for i := range len(s) {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst = append(dst, c)
	}
	return dst
}

// attr returns a as the redactor passes it on, and reports whether that
// differs from a.
//
// The value of a deny-listed key becomes "[redacted]" whatever its kind, a
// group included, and is not looked at. Any other value is resolved, which
// turns a Secret into "[redacted]", and the members of a group are redacted
// in turn.
func (d *denyList) attr(a slog.Attr) (slog.Attr, bool) {
	if d.has(a.Key) {
		return slog.String(a.Key, redacted), true
	}
	changed := false
	if a.Value.Kind() == slog.KindLogValuer {
		a.Value, changed = a.Value.Resolve(), true
	}
	if a.Value.Kind() == slog.KindGroup {
		if members, c := d.attrs(a.Value.Group()); c {
			a.Value, changed = slog.GroupValue(members...), true
		}
	}
	return a, changed
}

// attrs redacts every attribute of as. When none changes it returns as itself
// and false. Otherwise it returns a new slice: as is never written, because it
// may back a group value that the caller still holds.
func (d *denyList) attrs(as []slog.Attr) ([]slog.Attr, bool) {
	var out []slog.Attr
	for i, a := range as {
		if ra, changed := d.attr(a); changed {
			if out == nil {
				out = slices.Clone(as)
			}
			out[i] = ra
		}
	}
	if out == nil {
		return as, false
	}
	return out, true
}
