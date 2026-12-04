package auth_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"marigold/internal/auth"
)

// The two forms of a canonical contact, as the contract writes them.
var (
	canonicalEmail = regexp.MustCompile(`^[a-z0-9.!#$%&'*+/=?^_{|}~-]{1,64}@[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	canonicalPhone = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
)

// longDomain returns a domain of n bytes made of labels of at most 63 bytes
// and a last label of at least two bytes.
func longDomain(n int) string {
	var labels []string
	for n > 64 {
		labels = append(labels, strings.Repeat("d", 63))
		n -= 64 // the label and its dot
	}
	labels = append(labels, strings.Repeat("e", n))
	return strings.Join(labels, ".")
}

// AC-03-15: NormalizeContact returns the canonical form of a valid email
// address (trimmed, lower-cased) and of a valid E.164 phone number (trimmed,
// without spaces, hyphens and parentheses), and is idempotent on its results.
func TestNormalizeContactReturnsTheCanonicalForm(t *testing.T) {
	address254 := strings.Repeat("l", 64) + "@" + longDomain(189)
	if len(address254) != 254 {
		t.Fatalf("test error: the address of 254 bytes has %d", len(address254))
	}
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"a short email address", "a@b.co", "a@b.co"},
		{"an email address in mixed case with white space around", " Guest@Example.COM ", "guest@example.com"},
		{"an email address with a tag and a subdomain", "x.y+tag@sub.example.org", "x.y+tag@sub.example.org"},
		{"an email address between a tab and a newline", "\tGuest-7F3A@Example.com\n", "guest-7f3a@example.com"},
		{"an email address with every special character of the local part", "a.!#$%&'*+/=?^_{|}~-z@example.com", "a.!#$%&'*+/=?^_{|}~-z@example.com"},
		{"an email address with a hyphen inside a label", "guest@my-host.example.com", "guest@my-host.example.com"},
		{"a local part of 64 bytes", strings.Repeat("l", 64) + "@b.co", strings.Repeat("l", 64) + "@b.co"},
		{"a label of 63 bytes", "a@" + strings.Repeat("d", 63) + ".co", "a@" + strings.Repeat("d", 63) + ".co"},
		{"an address of 254 bytes", address254, address254},
		{"an upper-case address of 254 bytes", strings.ToUpper(address254), address254},

		{"a phone number", "+8801700000000", "+8801700000000"},
		{"a phone number with spaces, parentheses and a hyphen", "+1 (415) 555-0100", "+14155550100"},
		{"a phone number with white space around", "  +8801700000000\n", "+8801700000000"},
		{"a phone number of 8 digits", "+12345678", "+12345678"},
		{"a phone number of 15 digits", "+123456789012345", "+123456789012345"},
		{"a phone number of 15 digits with hyphens", "+12345-67890-12345", "+123456789012345"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := auth.NormalizeContact(tc.in)
			if err != nil {
				t.Fatalf("NormalizeContact returned the error %v, want nil", err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeContact = %q, want %q", got, tc.want)
			}
			again, err := auth.NormalizeContact(got)
			if err != nil || again != got {
				t.Errorf("NormalizeContact of its own result = %q, %v, want the same result and nil", again, err)
			}
		})
	}
}

// AC-03-15: every input that is neither an email address nor an E.164 phone
// number, the empty string included, returns "" and ErrInvalidContact.
func TestNormalizeContactRejectsEverythingElse(t *testing.T) {
	address255 := strings.Repeat("l", 64) + "@" + longDomain(190)
	if len(address255) != 255 {
		t.Fatalf("test error: the address of 255 bytes has %d", len(address255))
	}
	tests := []struct {
		name string
		in   string
	}{
		{"the empty string", ""},
		{"white space only", "   "},
		{"a domain of one label", "a@b"},
		{"no local part", "@b.co"},
		{"no domain", "a@"},
		{"two at signs", "a@@b.co"},
		{"a space in the local part", "a b@c.de"},
		{"a label that begins with a hyphen", "a@-b.co"},
		{"a label that ends with a hyphen", "a@b-.co"},
		{"an empty label", "a@b..co"},
		{"a trailing dot", "a@b.co."},
		{"a local part of 65 bytes", strings.Repeat("l", 65) + "@b.co"},
		{"a label of 64 bytes", "a@" + strings.Repeat("d", 64) + ".co"},
		{"an address of 255 bytes", address255},
		{"a non-ASCII local part", "gäst@example.com"},
		{"a local part in Bangla", "অতিথি@example.com"},
		{"a non-ASCII domain", "guest@exämple.com"},
		{"a name before the address", "Guest <guest@example.com>"},

		{"a phone number without a plus", "01700000000"},
		{"a phone number without a plus and with a country code", "8801700000000"},
		{"a phone number that begins with zero", "+0123456789"},
		{"a phone number of 7 digits", "+1234567"},
		{"a phone number of 16 digits", "+1234567890123456"},
		{"letters in a phone number", "+12ab345678"},
		{"dots in a phone number", "+1.415.5550100"},
		{"a plus only", "+"},
		{"two plus signs", "++8801700000000"},
		{"Bangla digits", "+৮৮০১৭০০০০০০০০"},
		{"a word", "nope"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := auth.NormalizeContact(tc.in)
			if !errors.Is(err, auth.ErrInvalidContact) {
				t.Errorf("NormalizeContact returned the error %v, want ErrInvalidContact", err)
			}
			if got != "" {
				t.Errorf("NormalizeContact returned %q next to its error, want \"\"", got)
			}
		})
	}
}

// AC-03-15: NormalizeContact never panics; an error is ErrInvalidContact with
// an empty result; a result has one of the two canonical forms and normalises
// to itself.
func FuzzNormalizeContact(f *testing.F) {
	for _, seed := range []string{
		"", "   ", "a@b.co", " Guest@Example.COM ", "x.y+tag@sub.example.org", "a@b", "@b.co", "a@", "a@@b.co",
		"a b@c.de", "a@-b.co", "gäst@example.com", "অতিথি@example.com", "+8801700000000", "+1 (415) 555-0100",
		"+12345678", "+123456789012345", "01700000000", "+0123456789", "+1234567", "+1234567890123456",
		"+12ab345678", "+1.415.5550100", "\x00@\xff.co", "+৮৮০১৭০০০০০০০০", strings.Repeat("l", 65) + "@b.co",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got, err := auth.NormalizeContact(in)
		if err != nil {
			if !errors.Is(err, auth.ErrInvalidContact) {
				t.Fatalf("NormalizeContact(%q) returned the error %v, want ErrInvalidContact", in, err)
			}
			if got != "" {
				t.Fatalf("NormalizeContact(%q) returned %q next to its error, want \"\"", in, got)
			}
			return
		}
		email := canonicalEmail.MatchString(got) && len(got) <= 254
		if !email && !canonicalPhone.MatchString(got) {
			t.Fatalf("NormalizeContact(%q) = %q, which is neither a canonical email address nor an E.164 number", in, got)
		}
		again, err := auth.NormalizeContact(got)
		if err != nil || again != got {
			t.Fatalf("NormalizeContact(%q) = %q, but NormalizeContact of that is %q, %v", in, got, again, err)
		}
	})
}
