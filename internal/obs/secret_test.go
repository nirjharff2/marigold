package obs_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"marigold/internal/obs"
)

// secretValues are secrets of several kinds and scripts: a password, a DSN,
// names in Bangla, Devanagari and Nastaliq, and texts with awkward bytes.
var secretValues = []string{
	"hunter2",
	"postgres://marigold:hunter2@db:5432/marigold",
	"আয়েশা সিদ্দিকা",
	"प्रिया शर्मा",
	"عائشہ صدیقی",
	" spaces kept ",
	"line\nbreak",
	"\xff\xfe not UTF-8",
}

// AC-00-16: Secret.Reveal returns the original string, for every value.
func TestSecretRevealReturnsTheOriginalString(t *testing.T) {
	values := append([]string{"", redacted}, secretValues...)
	for _, v := range values {
		if got := obs.Secret(v).Reveal(); got != v {
			t.Errorf("Secret(%q).Reveal() = %q, want the original string", v, got)
		}
	}
	if got := obs.Secret("hunter2").Reveal(); got != "hunter2" {
		t.Errorf(`Secret("hunter2").Reveal() = %q, want "hunter2"`, got)
	}
}

// AC-00-16: String returns "[redacted]" for every value, the empty one
// included, so fmt.Sprint, %s, %v, %+v and %q, and a struct with an exported
// Secret field printed with %v or %+v, never show the secret.
func TestSecretNeverFormatsItsValue(t *testing.T) {
	type connection struct {
		Name string
		DSN  obs.Secret
	}
	values := append([]string{""}, secretValues...)
	for _, v := range values {
		s := obs.Secret(v)
		if got := s.String(); got != redacted {
			t.Errorf("Secret(%q).String() = %q, want %q", v, got, redacted)
		}
		formatted := []struct {
			how string
			got string
		}{
			{"fmt.Sprint", fmt.Sprint(s)},
			{"fmt.Sprintln", fmt.Sprintln(s)},
			{"%s", fmt.Sprintf("%s", s)},
			{"%v", fmt.Sprintf("%v", s)},
			{"%+v", fmt.Sprintf("%+v", s)},
			{"%q", fmt.Sprintf("%q", s)},
			{"%v in a sentence", fmt.Sprintf("connecting to %v now", s)},
			{"struct with %v", fmt.Sprintf("%v", connection{Name: "primary", DSN: s})},
			{"struct with %+v", fmt.Sprintf("%+v", connection{Name: "primary", DSN: s})},
			{"pointer to struct with %+v", fmt.Sprintf("%+v", &connection{Name: "primary", DSN: s})},
		}
		for _, f := range formatted {
			if !strings.Contains(f.got, redacted) {
				t.Errorf("Secret(%q) formatted with %s gives %q, want it to contain %q", v, f.how, f.got, redacted)
			}
			if v != "" && strings.Contains(f.got, v) {
				t.Errorf("Secret(%q) formatted with %s shows the secret: %q", v, f.how, f.got)
			}
		}
	}

	hunter := obs.Secret("hunter2")
	for _, got := range []string{hunter.String(), fmt.Sprint(hunter), fmt.Sprintf("%s|%v|%+v|%q", hunter, hunter, hunter, hunter)} {
		if strings.Contains(got, "hunter2") || !strings.Contains(got, redacted) {
			t.Errorf(`Secret("hunter2") formatted as %q, want %q and never the secret`, got, redacted)
		}
	}
}

// AC-00-16: LogValue returns slog.StringValue("[redacted]") for every value,
// the empty one included.
func TestSecretLogValueIsTheReplacementText(t *testing.T) {
	var _ slog.LogValuer = obs.Secret("")
	var _ fmt.Stringer = obs.Secret("")

	values := append([]string{""}, secretValues...)
	for _, v := range values {
		got := obs.Secret(v).LogValue()
		if got.Kind() != slog.KindString {
			t.Errorf("Secret(%q).LogValue() has the kind %v, want %v", v, got.Kind(), slog.KindString)
		}
		if got.String() != redacted {
			t.Errorf("Secret(%q).LogValue() holds %q, want %q", v, got.String(), redacted)
		}
		if !got.Equal(slog.StringValue(redacted)) {
			t.Errorf("Secret(%q).LogValue() does not equal slog.StringValue(%q)", v, redacted)
		}
	}
}

// AC-00-16: FactRef(key) equals slog.String("fact", "fact:"+key) for every
// key, without validation.
func TestFactRefIsTheFactKeyAsAnAttribute(t *testing.T) {
	if !obs.FactRef("bride").Equal(slog.String("fact", "fact:bride")) {
		t.Errorf(`FactRef("bride") = %v, want fact=fact:bride`, obs.FactRef("bride"))
	}
	for _, key := range []string{"groom", "venue.name", "date", "", "কনে", "with space", "fact:bride", "UPPER"} {
		got := obs.FactRef(key)
		if want := slog.String("fact", "fact:"+key); !got.Equal(want) {
			t.Errorf("FactRef(%q) = %v, want %v", key, got, want)
		}
		if got.Key != "fact" || got.Value.Kind() != slog.KindString {
			t.Errorf("FactRef(%q) has the key %q and the kind %v, want the key fact and a string", key, got.Key, got.Value.Kind())
		}
	}
}

// AC-00-16: the key "fact" is not on the deny list, so a fact reference is
// logged as it is: at top level, added with With and inside a group.
func TestFactRefIsLoggedUnredacted(t *testing.T) {
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)

			log.Info("fact confirmed", obs.FactRef("bride"))
			log.With(obs.FactRef("groom")).Info("fact confirmed")
			log.Info("fact confirmed", slog.Group("gate", obs.FactRef("venue")))

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 3 {
				t.Fatalf("the logger wrote %d lines for 3 records:\n%s", len(docs), buf.Bytes())
			}
			checkMember(t, docs[0], "fact:bride", "fact")
			checkMember(t, docs[1], "fact:groom", "fact")
			checkMember(t, docs[2], "fact:venue", "gate", "fact")
			if bytes.Contains(buf.Bytes(), []byte(redacted)) {
				t.Errorf("a fact reference was redacted:\n%s", buf.Bytes())
			}
		})
	}
}
