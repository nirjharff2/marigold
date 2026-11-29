package obs_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"
	"time"

	"marigold/internal/obs"
)

// leak is a value that must never reach a log line. It needs no escaping in
// JSON or in the text format, so a plain byte search finds it wherever it
// would be written.
const leak = "s3cr3t-zz91-7f3a"

// checkNoLeak asserts that none of the texts occurs in the log output.
func checkNoLeak(t *testing.T, out []byte, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if bytes.Contains(out, []byte(text)) {
			t.Errorf("the output contains %q, which had to be redacted:\n%s", text, out)
		}
	}
}

// contactCard is a slog.LogValuer that resolves to a group with one
// deny-listed member and one that is not.
type contactCard struct{ phone string }

func (c contactCard) LogValue() slog.Value {
	return slog.GroupValue(slog.String("contact", c.phone), slog.Int("n", 1))
}

// guestList is a slog.LogValuer whose group holds another LogValuer.
type guestList struct{ first contactCard }

func (g guestList) LogValue() slog.Value {
	return slog.GroupValue(slog.Any("first", g.first), slog.String("password", g.first.phone))
}

// vault is a slog.LogValuer that resolves to a Secret, which is a LogValuer
// itself.
type vault struct{ dsn string }

func (v vault) LogValue() slog.Value { return slog.AnyValue(obs.Secret(v.dsn)) }

// envelope is a slog.LogValuer that resolves to another LogValuer, which
// resolves to a group: slog.Value.Resolve follows the chain.
type envelope struct{ card contactCard }

func (e envelope) LogValue() slog.Value { return slog.AnyValue(e.card) }

// captureHandler is a slog.Handler that keeps the records it is handed. It
// stands in for next where a test must see exactly what the redactor passes
// on. Handlers derived from it are the handler itself.
type captureHandler struct {
	min slog.Level

	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.min }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *captureHandler) WithGroup(string) slog.Handler { return h }

// Records returns the records handled so far.
func (h *captureHandler) Records() []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.records)
}

// flattenAttrs lists the attributes of r in order as "path=value", the members
// of groups under the dotted path of their group. Values are resolved first.
func flattenAttrs(r slog.Record) []string {
	var out []string
	var walk func(prefix string, a slog.Attr)
	walk = func(prefix string, a slog.Attr) {
		v := a.Value.Resolve()
		if v.Kind() == slog.KindGroup {
			for _, m := range v.Group() {
				walk(prefix+a.Key+".", m)
			}
			return
		}
		out = append(out, prefix+a.Key+"="+v.String())
	}
	r.Attrs(func(a slog.Attr) bool {
		walk("", a)
		return true
	})
	return out
}

// rawAttrs lists the attributes of r in order as "path=value" without
// resolving them: the members of groups under the dotted path of their group,
// a Secret as the text it hides, any other slog.LogValuer by its Go type.
func rawAttrs(r slog.Record) []string {
	var out []string
	var walk func(prefix string, a slog.Attr)
	walk = func(prefix string, a slog.Attr) {
		switch a.Value.Kind() {
		case slog.KindGroup:
			for _, m := range a.Value.Group() {
				walk(prefix+a.Key+".", m)
			}
		case slog.KindLogValuer:
			if s, ok := a.Value.Any().(obs.Secret); ok {
				out = append(out, prefix+a.Key+"=Secret("+string(s)+")")
				return
			}
			out = append(out, fmt.Sprintf("%s%s=%T", prefix, a.Key, a.Value.Any()))
		default:
			out = append(out, prefix+a.Key+"="+a.Value.String())
		}
	}
	r.Attrs(func(a slog.Attr) bool {
		walk("", a)
		return true
	})
	return out
}

// callerPC returns a program counter inside its caller.
func callerPC() uintptr {
	var pcs [1]uintptr
	runtime.Callers(2, pcs[:])
	return pcs[0]
}

// AC-00-4: the redactor replaces the value of a deny-listed key with the
// string "[redacted]" at top level and inside nested groups, matches keys
// without regard to case, covers all thirteen built-in keys and every kind of
// value, and the line never contains the original value.
func TestRedactReplacesDenyListedKeys(t *testing.T) {
	type testCase struct {
		name  string
		args  []any
		path  []string // the member that must be "[redacted]"
		leaks []string // texts the line must not contain
	}
	tests := []testCase{
		{"top level", []any{"password", leak}, []string{"password"}, []string{leak}},
		{"inside a group", []any{slog.Group("req", slog.String("token", leak))}, []string{"req", "token"}, []string{leak}},
		{"inside a group nested two deep",
			[]any{slog.Group("req", slog.Group("headers", slog.String("cookie", leak)))},
			[]string{"req", "headers", "cookie"}, []string{leak}},
		{"inside a group nested three deep",
			[]any{slog.Group("run", slog.Group("step", slog.Group("call", slog.String("otp", leak))))},
			[]string{"run", "step", "call", "otp"}, []string{leak}},
		{"mixed case Authorization", []any{"Authorization", "Bearer " + leak}, []string{"Authorization"}, []string{leak, "Bearer"}},
		{"upper case SET-COOKIE", []any{"SET-COOKIE", "mg_session=" + leak}, []string{"SET-COOKIE"}, []string{leak, "mg_session"}},
		{"upper case PASSWORD", []any{"PASSWORD", leak}, []string{"PASSWORD"}, []string{leak}},
		{"capitalised Password", []any{"Password", leak}, []string{"Password"}, []string{leak}},
		{"mixed case inside a group", []any{slog.Group("req", slog.String("Api_Key", leak))}, []string{"req", "Api_Key"}, []string{leak}},
		{"string value", []any{slog.String("dsn", leak)}, []string{"dsn"}, []string{leak}},
		{"int value", []any{slog.Int("otp", 4815162342)}, []string{"otp"}, []string{"4815162342"}},
		{"int64 value", []any{slog.Int64("code", 4815162342)}, []string{"code"}, []string{"4815162342"}},
		{"uint64 value", []any{slog.Uint64("code", 4815162342)}, []string{"code"}, []string{"4815162342"}},
		{"float value", []any{slog.Float64("value", 4815162342.5)}, []string{"value"}, []string{"4815162342"}},
		{"bool value", []any{slog.Bool("secret", true)}, []string{"secret"}, nil},
		{"duration value", []any{slog.Duration("code", 4815162342*time.Nanosecond)}, []string{"code"}, []string{"4815162342", "4.815162342"}},
		{"time value", []any{slog.Time("token", time.Date(1999, time.December, 31, 23, 59, 58, 0, time.UTC))}, []string{"token"}, []string{"1999-12-31"}},
		{"slog.Any with a struct", []any{slog.Any("contact", struct{ Phone string }{leak})}, []string{"contact"}, []string{leak}},
		{"slog.Any with a slice", []any{slog.Any("cookie", []string{leak})}, []string{"cookie"}, []string{leak}},
		{"slog.Any with a map", []any{slog.Any("value", map[string]string{"phone": leak})}, []string{"value"}, []string{leak}},
		{"slog.Any with an error", []any{slog.Any("dsn", errors.New(leak))}, []string{"dsn"}, []string{leak}},
		{"slog.Any with nil", []any{slog.Any("token", nil)}, []string{"token"}, nil},
	}
	if len(builtinDenyKeys) != 13 {
		t.Fatalf("test error: the built-in deny list has thirteen keys, the test lists %d", len(builtinDenyKeys))
	}
	for _, key := range builtinDenyKeys {
		upper := strings.ToUpper(key)
		tests = append(tests,
			testCase{"built-in key " + key, []any{key, leak}, []string{key}, []string{leak}},
			testCase{"built-in key " + upper, []any{upper, leak}, []string{upper}, []string{leak}},
			testCase{"built-in key " + key + " inside a group", []any{slog.Group("g", slog.String(key, leak))}, []string{"g", key}, []string{leak}},
		)
	}

	for _, target := range redactingLoggers {
		for _, tc := range tests {
			t.Run(target.name+"/"+tc.name, func(t *testing.T) {
				var buf bytes.Buffer
				target.new(&buf).Info("m", tc.args...)
				doc := decodeLine(t, buf.Bytes())
				checkMember(t, doc, redacted, tc.path...)
				checkNoLeak(t, buf.Bytes(), tc.leaks...)
			})
		}
	}
}

// AC-00-4: a line built from an obs.Secret contains "[redacted]" and never the
// secret's bytes: under a key that is not deny-listed, inside groups, added
// with With, under WithGroup, and formatted into the message with %v.
func TestRedactSecretNeverReachesALine(t *testing.T) {
	secrets := []struct {
		name   string
		value  string
		pieces []string // parts of the value that must not be written either
	}{
		{"a DSN", "postgres://marigold:hunter2@db:5432/marigold", []string{"hunter2"}},
		{"a name in Bangla", "আয়েশা সিদ্দিকা", []string{"আয়েশা", "সিদ্দিকা"}},
		{"a name in Devanagari", "प्रिया शर्मा", []string{"प्रिया", "शर्मा"}},
		{"a name in Nastaliq", "عائشہ صدیقی", []string{"عائشہ", "صدیقی"}},
	}
	tests := []struct {
		name string
		log  func(log *slog.Logger, secret obs.Secret)
		path []string // the member that must be "[redacted]"
		want string   // its value; "[redacted]" when empty
	}{
		{"under a key that is not deny-listed",
			func(log *slog.Logger, secret obs.Secret) { log.Info("connecting", "db", secret) },
			[]string{"db"}, ""},
		{"as slog.Any",
			func(log *slog.Logger, secret obs.Secret) { log.Info("connecting", slog.Any("db", secret)) },
			[]string{"db"}, ""},
		{"inside a group",
			func(log *slog.Logger, secret obs.Secret) {
				log.Info("connecting", slog.Group("conn", slog.Any("primary", secret)))
			},
			[]string{"conn", "primary"}, ""},
		{"inside a group nested two deep",
			func(log *slog.Logger, secret obs.Secret) {
				log.Info("connecting", slog.Group("conn", slog.Group("pool", slog.Any("primary", secret))))
			},
			[]string{"conn", "pool", "primary"}, ""},
		{"added with With",
			func(log *slog.Logger, secret obs.Secret) { log.With("db", secret).Info("connecting") },
			[]string{"db"}, ""},
		{"under WithGroup",
			func(log *slog.Logger, secret obs.Secret) { log.WithGroup("conn").Info("connecting", "primary", secret) },
			[]string{"conn", "primary"}, ""},
		{"behind another LogValuer",
			func(log *slog.Logger, secret obs.Secret) { log.Info("connecting", "db", vault{secret.Reveal()}) },
			[]string{"db"}, ""},
		{"formatted into the message with %v",
			func(log *slog.Logger, secret obs.Secret) { log.Info(fmt.Sprintf("connecting to %v", secret)) },
			[]string{"msg"}, "connecting to [redacted]"},
		{"formatted into an attribute with %s",
			func(log *slog.Logger, secret obs.Secret) {
				log.Info("connecting", "target", fmt.Sprintf("db %s", secret))
			},
			[]string{"target"}, "db [redacted]"},
	}
	for _, target := range redactingLoggers {
		for _, secret := range secrets {
			for _, tc := range tests {
				t.Run(target.name+"/"+secret.name+"/"+tc.name, func(t *testing.T) {
					var buf bytes.Buffer
					tc.log(target.new(&buf), obs.Secret(secret.value))
					doc := decodeLine(t, buf.Bytes())
					want := tc.want
					if want == "" {
						want = redacted
					}
					checkMember(t, doc, want, tc.path...)
					if !bytes.Contains(buf.Bytes(), []byte(redacted)) {
						t.Errorf("the line does not contain %q:\n%s", redacted, buf.Bytes())
					}
					checkNoLeak(t, buf.Bytes(), secret.value)
					checkNoLeak(t, buf.Bytes(), secret.pieces...)
				})
			}
		}
	}
}

// AC-00-15: attributes added with With are redacted like those of the call.
func TestRedactCoversAttributesAddedWithWith(t *testing.T) {
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)

			log.With("token", leak).Info("m", "attempt", 1)
			log.With("token", leak).With("Password", leak, "worker", "w1").Info("m")
			log.With(slog.Group("req", slog.String("cookie", leak), slog.String("accept", "text/html"))).Info("m")

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 3 {
				t.Fatalf("the logger wrote %d lines for 3 records:\n%s", len(docs), buf.Bytes())
			}
			checkMember(t, docs[0], redacted, "token")
			checkMember(t, docs[0], float64(1), "attempt")
			checkMember(t, docs[1], redacted, "token")
			checkMember(t, docs[1], redacted, "Password")
			checkMember(t, docs[1], "w1", "worker")
			checkMember(t, docs[2], redacted, "req", "cookie")
			checkMember(t, docs[2], "text/html", "req", "accept")
			checkNoLeak(t, buf.Bytes(), leak)
		})
	}
}

// AC-00-15: attributes written under a group opened with WithGroup are
// redacted by their own keys, whether they come from With, from the call or
// from a group attribute.
func TestRedactCoversAttributesUnderWithGroup(t *testing.T) {
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)

			log.WithGroup("http").With("otp", leak).Info("m", "contact", leak, "method", "POST")
			log.WithGroup("a").WithGroup("b").Info("m", "password", leak, "n", 1)
			log.WithGroup("http").Info("m", slog.Group("headers", slog.String("Authorization", leak), slog.String("accept", "text/html")))

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 3 {
				t.Fatalf("the logger wrote %d lines for 3 records:\n%s", len(docs), buf.Bytes())
			}
			checkKeys(t, "the group http", object(t, docs[0], "http"), "otp", "contact", "method")
			checkMember(t, docs[0], redacted, "http", "otp")
			checkMember(t, docs[0], redacted, "http", "contact")
			checkMember(t, docs[0], "POST", "http", "method")
			checkMember(t, docs[1], redacted, "a", "b", "password")
			checkMember(t, docs[1], float64(1), "a", "b", "n")
			checkMember(t, docs[2], redacted, "http", "headers", "Authorization")
			checkMember(t, docs[2], "text/html", "http", "headers", "accept")
			checkNoLeak(t, buf.Bytes(), leak)
		})
	}
}

// AC-00-15: the name given to WithGroup is not matched against the deny list;
// the attributes under that group are matched by their own keys.
func TestRedactDoesNotMatchTheNameGivenToWithGroup(t *testing.T) {
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)

			log.WithGroup("secret").Info("m", "a", "kept")
			log.WithGroup("token").With("b", "kept").Info("m", "password", leak)

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 2 {
				t.Fatalf("the logger wrote %d lines for 2 records:\n%s", len(docs), buf.Bytes())
			}
			checkKeys(t, "the group secret", object(t, docs[0], "secret"), "a")
			checkMember(t, docs[0], "kept", "secret", "a")
			checkKeys(t, "the group token", object(t, docs[1], "token"), "b", "password")
			checkMember(t, docs[1], "kept", "token", "b")
			checkMember(t, docs[1], redacted, "token", "password")
			checkNoLeak(t, buf.Bytes(), leak)
		})
	}
}

// AC-00-15: a slog.LogValuer is resolved before it is examined: one that
// resolves to a group, directly or through further LogValuers, is traversed
// like any group, at any depth and also when it was added with With.
func TestRedactTraversesGroupsProducedByALogValuer(t *testing.T) {
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)

			log.Info("m", "guest", contactCard{leak})
			log.Info("m", slog.Group("party", slog.Any("guest", contactCard{leak})))
			log.Info("m", "guests", guestList{contactCard{leak}})
			log.With("guest", contactCard{leak}).Info("m")
			log.WithGroup("party").Info("m", "guest", contactCard{leak})
			log.Info("m", "guest", envelope{contactCard{leak}})

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 6 {
				t.Fatalf("the logger wrote %d lines for 6 records:\n%s", len(docs), buf.Bytes())
			}
			checkKeys(t, "the group guest", object(t, docs[0], "guest"), "contact", "n")
			checkMember(t, docs[0], redacted, "guest", "contact")
			checkMember(t, docs[0], float64(1), "guest", "n")

			checkMember(t, docs[1], redacted, "party", "guest", "contact")
			checkMember(t, docs[1], float64(1), "party", "guest", "n")

			checkMember(t, docs[2], redacted, "guests", "first", "contact")
			checkMember(t, docs[2], float64(1), "guests", "first", "n")
			checkMember(t, docs[2], redacted, "guests", "password")

			checkMember(t, docs[3], redacted, "guest", "contact")
			checkMember(t, docs[3], float64(1), "guest", "n")

			checkMember(t, docs[4], redacted, "party", "guest", "contact")
			checkMember(t, docs[4], float64(1), "party", "guest", "n")

			checkMember(t, docs[5], redacted, "guest", "contact")
			checkMember(t, docs[5], float64(1), "guest", "n")
			checkNoLeak(t, buf.Bytes(), leak)
		})
	}
}

// AC-00-15: a group attribute whose own key is deny-listed is replaced as a
// whole by the string "[redacted]": none of its members is written.
func TestRedactReplacesAGroupWhoseOwnKeyIsDenyListed(t *testing.T) {
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)

			log.Info("m", slog.Group("secret", slog.String("inner", leak), slog.Int("depth", 1)))
			log.Info("m", slog.Group("req", slog.Group("Cookie", slog.String("session", leak)), slog.String("accept", "text/html")))
			log.Info("m", "contact", contactCard{leak})
			log.With(slog.Group("token", slog.String("inner", leak))).Info("m")

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 4 {
				t.Fatalf("the logger wrote %d lines for 4 records:\n%s", len(docs), buf.Bytes())
			}
			checkMember(t, docs[0], redacted, "secret")
			checkMember(t, docs[1], redacted, "req", "Cookie")
			checkMember(t, docs[1], "text/html", "req", "accept")
			checkMember(t, docs[2], redacted, "contact")
			checkMember(t, docs[3], redacted, "token")
			checkNoLeak(t, buf.Bytes(), leak, "inner", "depth", "session")
		})
	}
}

// AC-00-15: extra deny keys extend the built-in list and match without regard
// to ASCII case, at every depth and for derived handlers; a redactor without
// them leaves those keys alone.
func TestRedactExtraDenyKeysExtendTheBuiltInList(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(obs.NewRedactor(slog.NewJSONHandler(&buf, nil), "X-Extra", "session_id", "বরের_ফোন"))

	log.Info("m", "x-extra", leak, "X-EXTRA", leak, "Session_ID", leak, "password", leak, "accept", "text/html")
	log.Info("m", slog.Group("req", slog.String("X-Extra", leak), slog.String("method", "POST")))
	log.With("x-extra", leak).WithGroup("g").Info("m", "SESSION_ID", leak, "n", 1)
	log.Info("m", "বরের_ফোন", leak)

	docs := decodeLines(t, buf.Bytes())
	if len(docs) != 4 {
		t.Fatalf("the logger wrote %d lines for 4 records:\n%s", len(docs), buf.Bytes())
	}
	checkMember(t, docs[0], redacted, "x-extra")
	checkMember(t, docs[0], redacted, "X-EXTRA")
	checkMember(t, docs[0], redacted, "Session_ID")
	checkMember(t, docs[0], redacted, "password")
	checkMember(t, docs[0], "text/html", "accept")
	checkMember(t, docs[1], redacted, "req", "X-Extra")
	checkMember(t, docs[1], "POST", "req", "method")
	checkMember(t, docs[2], redacted, "x-extra")
	checkMember(t, docs[2], redacted, "g", "SESSION_ID")
	checkMember(t, docs[2], float64(1), "g", "n")
	checkMember(t, docs[3], redacted, "বরের_ফোন")
	checkNoLeak(t, buf.Bytes(), leak)

	t.Run("without the extra keys", func(t *testing.T) {
		var buf bytes.Buffer
		plain := slog.New(obs.NewRedactor(slog.NewJSONHandler(&buf, nil)))
		plain.Info("m", "x-extra", "kept-1", "session_id", "kept-2")
		doc := decodeLine(t, buf.Bytes())
		checkMember(t, doc, "kept-1", "x-extra")
		checkMember(t, doc, "kept-2", "session_id")
	})
}

// AC-00-15: a key matches a deny-listed key as a whole only. There is no
// substring, prefix or suffix matching, and other attributes keep their values
// and JSON types.
func TestRedactMatchesWholeKeysOnly(t *testing.T) {
	keys := []string{
		"user_token", "passwords", "token_id", "xtoken", "my_password", "secret_key",
		"api-key", "apikey", "set_cookie", "cookies", "codes", "zip_code", "values",
		"fact", "fact_values", "contacts", "otp2", "dsn_name", "auth", "x-extra",
	}
	for _, target := range redactingLoggers {
		t.Run(target.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := target.new(&buf)
			for i, key := range keys {
				log.Info("m", key, fmt.Sprintf("kept-%d", i), slog.Group("g", slog.String(key, fmt.Sprintf("kept-in-group-%d", i))))
			}
			log.Info("m", "user_token", "u-17", "count", 3, "accept", "text/html", "ok", true)

			docs := decodeLines(t, buf.Bytes())
			if len(docs) != len(keys)+1 {
				t.Fatalf("the logger wrote %d lines for %d records:\n%s", len(docs), len(keys)+1, buf.Bytes())
			}
			for i, key := range keys {
				checkMember(t, docs[i], fmt.Sprintf("kept-%d", i), key)
				checkMember(t, docs[i], fmt.Sprintf("kept-in-group-%d", i), "g", key)
			}
			last := docs[len(keys)]
			checkMember(t, last, "u-17", "user_token")
			checkMember(t, last, float64(3), "count")
			checkMember(t, last, "text/html", "accept")
			checkMember(t, last, true, "ok")
			if bytes.Contains(buf.Bytes(), []byte(redacted)) {
				t.Errorf("an attribute whose key is not deny-listed was redacted:\n%s", buf.Bytes())
			}
		})
	}
}

// AC-00-15: an empty string among the extra deny keys is ignored, so an
// attribute with an empty key is never replaced; the members of an inlined
// group are still matched by their own keys.
func TestRedactIgnoresAnEmptyDenyKey(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(obs.NewRedactor(slog.NewJSONHandler(&buf, nil), "", "x-extra", ""))

	log.Info("m",
		slog.String("", "kept-zz91"),
		slog.Group("", slog.String("accept", "text/html"), slog.String("token", leak)),
		"x-extra", leak,
	)

	doc := decodeLine(t, buf.Bytes())
	checkMember(t, doc, "kept-zz91", "")
	checkMember(t, doc, "text/html", "accept")
	checkMember(t, doc, redacted, "token")
	checkMember(t, doc, redacted, "x-extra")
	checkNoLeak(t, buf.Bytes(), leak)
}

// AC-00-15: a record without a deny-listed key or a Secret passes through
// unchanged: the wrapped handler writes the same bytes as it does without the
// redactor, with the same time, level, message, source and attributes in the
// same order.
func TestRedactLeavesOtherAttributesUnchanged(t *testing.T) {
	at := time.Date(2026, time.November, 30, 9, 0, 0, 123456789, time.UTC)
	r := slog.NewRecord(at, slog.LevelWarn, "disk almost full", callerPC())
	r.AddAttrs(
		slog.String("user_token", "u-17"),
		slog.Int("count", 3),
		slog.String("accept", "text/html"),
		slog.Float64("ratio", 0.25),
		slog.Bool("ok", true),
		slog.Duration("elapsed", 1500*time.Millisecond),
		slog.Time("at", at.Add(-time.Hour)),
		slog.Group("req",
			slog.String("method", "POST"),
			slog.Int("status", 201),
			slog.Group("headers", slog.String("accept", "application/json")),
		),
		slog.Any("tags", []string{"gold", "floral"}),
		slog.Any("err", errors.New("boom")),
		obs.FactRef("bride"),
	)
	opts := &slog.HandlerOptions{AddSource: true, Level: slog.LevelDebug}
	formats := []struct {
		name string
		new  func(w io.Writer) slog.Handler
	}{
		{"json", func(w io.Writer) slog.Handler { return slog.NewJSONHandler(w, opts) }},
		{"text", func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, opts) }},
	}
	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			var plain, wrapped bytes.Buffer
			if err := format.new(&plain).Handle(t.Context(), r.Clone()); err != nil {
				t.Fatalf("Handle of the plain handler: %v", err)
			}
			if err := obs.NewRedactor(format.new(&wrapped), "X-Extra").Handle(t.Context(), r.Clone()); err != nil {
				t.Fatalf("Handle of the redactor: %v", err)
			}
			if plain.Len() == 0 {
				t.Fatal("test error: the plain handler wrote nothing")
			}
			if !bytes.Equal(wrapped.Bytes(), plain.Bytes()) {
				t.Errorf("the redactor changed a record without deny-listed keys:\n got %s\nwant %s", wrapped.Bytes(), plain.Bytes())
			}
		})
	}

	t.Run("values and JSON types", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(obs.NewRedactor(slog.NewJSONHandler(&buf, nil), "X-Extra"))
		log.Info("m", "user_token", "u-17", "count", 3, "accept", "text/html", "x-extra", leak)
		doc := decodeLine(t, buf.Bytes())
		checkKeys(t, "the line", doc, "time", "level", "msg", "user_token", "count", "accept", "x-extra")
		checkMember(t, doc, "u-17", "user_token")
		checkMember(t, doc, float64(3), "count")
		checkMember(t, doc, "text/html", "accept")
		checkMember(t, doc, redacted, "x-extra")
	})
}

// AC-00-15: the redactor passes each record to next with the same time, level,
// message and program counter, and its attributes in the order in which it
// received them: redacted ones keep their place and their key, groups keep
// their members in order.
func TestRedactForwardsTheRecordInOrder(t *testing.T) {
	at := time.Date(2026, time.November, 30, 9, 0, 0, 123456789, time.UTC)
	r := slog.NewRecord(at, slog.LevelWarn+1, "disk almost full", callerPC())
	r.AddAttrs(
		slog.String("first", "1"),
		slog.String("password", leak),
		slog.Int("second", 2),
		slog.Group("req",
			slog.String("method", "POST"),
			slog.String("token", leak),
			slog.Group("headers", slog.String("Cookie", leak), slog.String("accept", "text/html")),
			slog.String("path", "/v1/cards"),
		),
		slog.String("Authorization", leak),
		slog.Bool("last", true),
		slog.Any("db", obs.Secret(leak)),
		slog.Any("guest", contactCard{leak}),
	)
	next := &captureHandler{min: slog.LevelDebug}
	if err := obs.NewRedactor(next).Handle(t.Context(), r); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	records := next.Records()
	if len(records) != 1 {
		t.Fatalf("next received %d records, want 1", len(records))
	}
	got := records[0]
	if !got.Time.Equal(at) {
		t.Errorf("next received the time %v, want %v", got.Time, at)
	}
	if got.Level != r.Level {
		t.Errorf("next received the level %v, want %v", got.Level, r.Level)
	}
	if got.Message != r.Message {
		t.Errorf("next received the message %q, want %q", got.Message, r.Message)
	}
	if got.PC != r.PC {
		t.Errorf("next received the program counter %#x, want %#x", got.PC, r.PC)
	}
	want := []string{
		"first=1",
		"password=" + redacted,
		"second=2",
		"req.method=POST",
		"req.token=" + redacted,
		"req.headers.Cookie=" + redacted,
		"req.headers.accept=text/html",
		"req.path=/v1/cards",
		"Authorization=" + redacted,
		"last=true",
		"db=" + redacted,
		"guest.contact=" + redacted,
		"guest.n=1",
	}
	if attrs := flattenAttrs(got); !slices.Equal(attrs, want) {
		t.Errorf("next received the attributes\n %q\nwant\n %q", attrs, want)
	}
}

// AC-00-15: Enabled of the redactor returns what next.Enabled returns, also
// for handlers derived with WithAttrs and WithGroup.
func TestRedactEnabledReturnsWhatNextReturns(t *testing.T) {
	levels := []slog.Level{slog.LevelDebug - 4, slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError, slog.LevelError + 4}
	for _, threshold := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError + 1} {
		next := &captureHandler{min: threshold}
		h := obs.NewRedactor(next)
		handlers := []struct {
			name string
			h    slog.Handler
		}{
			{"the handler", h},
			{"WithAttrs", h.WithAttrs([]slog.Attr{slog.String("worker", "w1")})},
			{"WithGroup", h.WithGroup("job")},
		}
		for _, hh := range handlers {
			for _, level := range levels {
				if got, want := hh.h.Enabled(t.Context(), level), next.Enabled(t.Context(), level); got != want {
					t.Errorf("next enabled from %v: %s.Enabled(%v) = %v, want %v", threshold, hh.name, level, got, want)
				}
			}
		}
	}

	t.Run("a wrapped handler of the standard library", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(obs.NewRedactor(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		log.Info("dropped", "password", leak)
		log.With("worker", "w1").WithGroup("job").Info("dropped")
		if buf.Len() != 0 {
			t.Fatalf("a record below the level of next was written:\n%s", buf.Bytes())
		}
		log.Warn("kept")
		checkMember(t, decodeLine(t, buf.Bytes()), "kept", "msg")
	})
}

// AC-00-15: the slog.Record given to Handle is not modified: after Handle,
// also after a second one, it still yields the original values, and so do the
// attribute slices of its groups.
func TestRedactDoesNotModifyTheRecordGivenToHandle(t *testing.T) {
	headers := []slog.Attr{slog.String("cookie", leak), slog.String("accept", "text/html")}
	r := slog.NewRecord(time.Date(2026, time.November, 30, 9, 0, 0, 0, time.UTC), slog.LevelInfo, "m", 0)
	// More attributes than a Record stores inline, so that some of them live
	// in the slice that copies of the record share.
	r.AddAttrs(
		slog.String("password", leak),
		slog.Int("count", 3),
		slog.Group("req", slog.Attr{Key: "headers", Value: slog.GroupValue(headers...)}),
		slog.Any("db", obs.Secret(leak)),
		slog.String("token", leak),
		slog.String("accept", "text/html"),
		slog.String("Authorization", leak),
		slog.Group("secret", slog.String("inner", leak)),
	)
	original := []string{
		"password=" + leak,
		"count=3",
		"req.headers.cookie=" + leak,
		"req.headers.accept=text/html",
		"db=Secret(" + leak + ")",
		"token=" + leak,
		"accept=text/html",
		"Authorization=" + leak,
		"secret.inner=" + leak,
	}
	if got := rawAttrs(r); !slices.Equal(got, original) {
		t.Fatalf("test error: the record holds %q before Handle, want %q", got, original)
	}

	var buf bytes.Buffer
	h := obs.NewRedactor(slog.NewJSONHandler(&buf, nil))
	for i := range 2 {
		if err := h.Handle(t.Context(), r); err != nil {
			t.Fatalf("Handle %d: %v", i+1, err)
		}
		if got := rawAttrs(r); !slices.Equal(got, original) {
			t.Fatalf("after Handle %d the record holds\n %q\nwant the original\n %q", i+1, got, original)
		}
	}
	if headers[0].Value.String() != leak || headers[1].Value.String() != "text/html" {
		t.Errorf("Handle modified the attribute slice of a group: %v", headers)
	}

	docs := decodeLines(t, buf.Bytes())
	if len(docs) != 2 {
		t.Fatalf("the handler wrote %d lines for 2 records:\n%s", len(docs), buf.Bytes())
	}
	for _, doc := range docs {
		checkMember(t, doc, redacted, "password")
		checkMember(t, doc, float64(3), "count")
		checkMember(t, doc, redacted, "req", "headers", "cookie")
		checkMember(t, doc, "text/html", "req", "headers", "accept")
		checkMember(t, doc, redacted, "db")
		checkMember(t, doc, redacted, "token")
		checkMember(t, doc, "text/html", "accept")
		checkMember(t, doc, redacted, "Authorization")
		checkMember(t, doc, redacted, "secret")
	}
	checkNoLeak(t, buf.Bytes(), leak)
}

// AC-00-15: the redactor satisfies testing/slogtest.TestHandler when the
// handler it wraps does.
func TestRedactHandlerPassesSlogtest(t *testing.T) {
	var buf bytes.Buffer
	h := obs.NewRedactor(slog.NewJSONHandler(&buf, nil))
	results := func() []map[string]any { return decodeLines(t, buf.Bytes()) }
	if err := slogtest.TestHandler(h, results); err != nil {
		t.Errorf("slogtest.TestHandler reports:\n%v", err)
	}
}

// AC-00-14: the redactor is safe for concurrent use: goroutines that derive
// handlers from one shared redactor and log through them at the same time get
// every record written and redacted.
func TestRedactHandlerIsSafeForConcurrentUse(t *testing.T) {
	const goroutines, records = 16, 25
	w := &recordingWriter{}
	shared := slog.New(obs.NewRedactor(slog.NewJSONHandler(w, nil), "x-extra")).With("token", leak).WithGroup("req")

	start := make(chan struct{})
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			<-start
			for i := range records {
				log := shared.With("x-extra", leak, "goroutine", g)
				log.WithGroup("job").Info("tick",
					"i", i,
					"password", leak,
					slog.Group("headers", slog.String("Cookie", leak), slog.String("accept", "text/html")),
					"guest", contactCard{leak},
				)
			}
		})
	}
	close(start)
	wg.Wait()

	writes := w.Writes()
	if len(writes) != goroutines*records {
		t.Fatalf("the writer received %d lines, want %d", len(writes), goroutines*records)
	}
	seen := map[[2]int]bool{}
	for _, p := range writes {
		doc := decodeLine(t, p)
		g, gok := member(t, doc, "req", "goroutine").(float64)
		i, iok := member(t, doc, "req", "job", "i").(float64)
		if !gok || !iok {
			t.Fatalf("a line lacks the numbers req.goroutine and req.job.i: %s", p)
		}
		seen[[2]int{int(g), int(i)}] = true
		checkMember(t, doc, redacted, "token")
		checkMember(t, doc, redacted, "req", "x-extra")
		checkMember(t, doc, redacted, "req", "job", "password")
		checkMember(t, doc, redacted, "req", "job", "headers", "Cookie")
		checkMember(t, doc, "text/html", "req", "job", "headers", "accept")
		checkMember(t, doc, redacted, "req", "job", "guest", "contact")
		checkNoLeak(t, p, leak)
	}
	if len(seen) != goroutines*records {
		t.Errorf("the writer received %d distinct records, want %d", len(seen), goroutines*records)
	}
}
