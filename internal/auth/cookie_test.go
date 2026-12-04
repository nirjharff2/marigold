package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"marigold/internal/auth"
)

// sampleToken has the form of a session token and names no session.
const sampleToken = "018f3a4e-7b1c-7d2e-8f30-123456789abc.AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

// onlyCookie parses the one Set-Cookie header of rec.
func onlyCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	lines := rec.Header().Values("Set-Cookie")
	if len(lines) != 1 {
		t.Fatalf("the response has %d Set-Cookie headers, want exactly one", len(lines))
	}
	c, err := http.ParseSetCookie(lines[0])
	if err != nil {
		t.Fatalf("the Set-Cookie header does not parse: %v", err)
	}
	return c
}

// AC-03-11: SessionFrom returns the session that WithSession put in the
// context and true, and the zero Session and false for a context without one.
func TestSessionFromReturnsWhatWithSessionStored(t *testing.T) {
	if got, ok := auth.SessionFrom(t.Context()); ok || got != (auth.Session{}) {
		t.Errorf("SessionFrom of a context without a session = %+v, %v, want the zero Session and false", got, ok)
	}

	want := auth.Session{UserID: uuid.NewV7(), ExpiresAt: epoch.Add(720 * time.Hour)}
	ctx := auth.WithSession(t.Context(), want)
	got, ok := auth.SessionFrom(ctx)
	if !ok || got != want {
		t.Errorf("SessionFrom(WithSession(ctx, s)) = %+v, %v, want %+v and true", got, ok, want)
	}

	// A context derived from it still carries the session; the parent does not.
	type key struct{}
	derived, cancel := context.WithCancel(context.WithValue(ctx, key{}, 1))
	defer cancel()
	if got, ok := auth.SessionFrom(derived); !ok || got != want {
		t.Errorf("SessionFrom of a derived context = %+v, %v, want %+v and true", got, ok, want)
	}
	if _, ok := auth.SessionFrom(t.Context()); ok {
		t.Error("WithSession changed the context it was derived from")
	}

	// The innermost session wins.
	other := auth.Session{UserID: uuid.NewV7(), ExpiresAt: epoch}
	if got, ok := auth.SessionFrom(auth.WithSession(ctx, other)); !ok || got != other {
		t.Errorf("SessionFrom after a second WithSession = %+v, %v, want the second session", got, ok)
	}
}

// AC-03-22: SetCookie adds one Set-Cookie header that parses to the name
// mg_session, the token as value, Path=/, HttpOnly, SameSite=Lax, the given
// expiry to the second, no Domain, and Secure exactly when asked.
func TestSetCookieWritesTheSessionCookie(t *testing.T) {
	if auth.CookieName != "mg_session" {
		t.Errorf("CookieName = %q, want \"mg_session\"", auth.CookieName)
	}
	expires := epoch.Add(720 * time.Hour)
	for _, secure := range []bool{false, true} {
		name := "not secure"
		if secure {
			name = "secure"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			rec.Header().Set("X-Kept", "yes")
			auth.SetCookie(rec, sampleToken, expires, secure)
			c := onlyCookie(t, rec)
			if c.Name != "mg_session" {
				t.Errorf("Name = %q, want \"mg_session\"", c.Name)
			}
			if c.Value != sampleToken {
				t.Errorf("Value is not the token: %d bytes, want %d", len(c.Value), len(sampleToken))
			}
			if c.Path != "/" {
				t.Errorf("Path = %q, want \"/\"", c.Path)
			}
			if !c.HttpOnly {
				t.Error("the cookie is not HttpOnly")
			}
			if c.SameSite != http.SameSiteLaxMode {
				t.Errorf("SameSite = %v, want Lax", c.SameSite)
			}
			if !c.Expires.Equal(expires) {
				t.Errorf("Expires = %v, want %v", c.Expires, expires)
			}
			if c.Secure != secure {
				t.Errorf("Secure = %v, want %v", c.Secure, secure)
			}
			if c.Domain != "" {
				t.Errorf("Domain = %q, want none", c.Domain)
			}
			if rec.Header().Get("X-Kept") != "yes" {
				t.Error("SetCookie removed a header that was set before")
			}
		})
	}

	t.Run("an expiry with a fraction of a second", func(t *testing.T) {
		rec := httptest.NewRecorder()
		auth.SetCookie(rec, sampleToken, expires.Add(400*time.Millisecond), false)
		if c := onlyCookie(t, rec); !c.Expires.Equal(expires) {
			t.Errorf("Expires = %v, want %v: the expiry to the second", c.Expires, expires)
		}
	})
}

// AC-03-22: ClearCookie adds one Set-Cookie header with the name, the path,
// HttpOnly, SameSite and Secure of SetCookie, an empty value and Max-Age=0.
func TestClearCookieDeletesTheSessionCookie(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "not secure"
		if secure {
			name = "secure"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			auth.ClearCookie(rec, secure)
			c := onlyCookie(t, rec)
			if c.Name != "mg_session" {
				t.Errorf("Name = %q, want \"mg_session\"", c.Name)
			}
			if c.Value != "" {
				t.Errorf("Value has %d bytes, want an empty value", len(c.Value))
			}
			if c.MaxAge >= 0 {
				t.Errorf("the parsed MaxAge is %d, want a negative one: the header must hold Max-Age=0", c.MaxAge)
			}
			if c.Path != "/" {
				t.Errorf("Path = %q, want \"/\"", c.Path)
			}
			if !c.HttpOnly {
				t.Error("the cookie is not HttpOnly")
			}
			if c.SameSite != http.SameSiteLaxMode {
				t.Errorf("SameSite = %v, want Lax", c.SameSite)
			}
			if c.Secure != secure {
				t.Errorf("Secure = %v, want %v", c.Secure, secure)
			}
			if c.Domain != "" {
				t.Errorf("Domain = %q, want none", c.Domain)
			}
		})
	}
}

// AC-03-22: a browser that received the cookie of SetCookie sends it back as
// the token of TokenFromRequest.
func TestSetCookieRoundTripsThroughTokenFromRequest(t *testing.T) {
	rec := httptest.NewRecorder()
	auth.SetCookie(rec, sampleToken, epoch.Add(time.Hour), true)
	c := onlyCookie(t, rec)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	if got := auth.TokenFromRequest(req); got != sampleToken {
		t.Errorf("TokenFromRequest returned %d bytes, want the token SetCookie wrote", len(got))
	}
}

// AC-03-11, AC-03-22: TokenFromRequest returns the value of the cookie
// mg_session when it is not empty; otherwise the rest of an Authorization
// header "Bearer <rest>", the scheme in any case; otherwise "". The cookie
// wins over the header.
func TestTokenFromRequest(t *testing.T) {
	const other = "018f3a4e-7b1c-7d2e-8f30-000000000000.HxwdHBsaGRgXFhUUExIREA8ODQwLCgkIBwYFBAMCAQA"
	type cookie struct{ name, value string }
	tests := []struct {
		name    string
		cookies []cookie
		header  []string // values of Authorization; nil when absent
		want    string
	}{
		{"neither a cookie nor a header", nil, nil, ""},
		{"the cookie only", []cookie{{auth.CookieName, sampleToken}}, nil, sampleToken},
		{"the header only", nil, []string{"Bearer " + sampleToken}, sampleToken},
		{"the header in lower case", nil, []string{"bearer " + sampleToken}, sampleToken},
		{"the header in upper case", nil, []string{"BEARER " + sampleToken}, sampleToken},
		{"the header in mixed case", nil, []string{"bEaReR " + sampleToken}, sampleToken},
		{"both: the cookie wins", []cookie{{auth.CookieName, sampleToken}}, []string{"Bearer " + other}, sampleToken},
		{"an empty cookie and a header: the header", []cookie{{auth.CookieName, ""}}, []string{"Bearer " + other}, other},
		{"an empty cookie and no header", []cookie{{auth.CookieName, ""}}, nil, ""},
		{"a cookie of another name", []cookie{{"session", sampleToken}}, nil, ""},
		{"a cookie of another name next to a header", []cookie{{"mg_session2", sampleToken}}, []string{"Bearer " + other}, other},
		{"the session cookie among others", []cookie{{"theme", "dark"}, {auth.CookieName, sampleToken}, {"lang", "bn"}}, nil, sampleToken},
		{"the scheme Basic", nil, []string{"Basic abc"}, ""},
		{"Bearer without a token", nil, []string{"Bearer"}, ""},
		{"Bearer and a space without a token", nil, []string{"Bearer "}, ""},
		{"an empty header", nil, []string{""}, ""},
		{"a token without a scheme", nil, []string{sampleToken}, ""},
		{"a scheme that only begins with Bearer", nil, []string{"Bearerx " + sampleToken}, ""},
		{"no space after the scheme", nil, []string{"Bearer" + sampleToken}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			for _, c := range tc.cookies {
				req.AddCookie(&http.Cookie{Name: c.name, Value: c.value})
			}
			for _, h := range tc.header {
				req.Header.Add("Authorization", h)
			}
			if got := auth.TokenFromRequest(req); got != tc.want {
				t.Errorf("TokenFromRequest returned %q, want %q", got, tc.want)
			}
		})
	}
}

// AC-03-22: TokenFromRequest never panics, whatever the Authorization header
// holds. Without a cookie its result is "" or the rest of the header after a
// scheme that is Bearer in any case and one space.
func FuzzTokenFromRequest(f *testing.F) {
	for _, seed := range []string{
		"", "Bearer", "Bearer ", "Bearer x", "bearer " + sampleToken, "BEARER \x00", "Basic abc", "Bearer  two spaces",
		"Bear", " Bearer x", "Bearer\tx", "Bearer অতিথি", "\xff\xfe", "Bearerx y", sampleToken,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, header string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.Header["Authorization"] = []string{header}
		got := auth.TokenFromRequest(req)
		if got == "" {
			return
		}
		const scheme = "bearer "
		if len(header) <= len(scheme) || !strings.EqualFold(header[:len(scheme)], scheme) {
			t.Fatalf("TokenFromRequest returned %q for the header %q, which is not \"Bearer <token>\"", got, header)
		}
		if !strings.HasSuffix(header, got) {
			t.Fatalf("TokenFromRequest returned %q, which is not the end of the header %q", got, header)
		}
	})
}
