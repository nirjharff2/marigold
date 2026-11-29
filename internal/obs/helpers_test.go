package obs_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"marigold/internal/obs"
)

// redacted is the replacement text of the contract.
const redacted = "[redacted]"

// builtinDenyKeys is the built-in deny list of the contract: exactly thirteen
// keys.
var builtinDenyKeys = []string{
	"authorization", "cookie", "set-cookie", "password", "token", "secret",
	"api_key", "otp", "code", "dsn", "value", "fact_value", "contact",
}

// redactingLogger is one way to obtain a JSON logger whose attributes pass
// through the redactor with the built-in deny list.
type redactingLogger struct {
	name string
	new  func(w io.Writer) *slog.Logger
}

// redactingLoggers lists the two ways the contract offers: the redactor
// wrapped around a handler of the standard library, and NewLogger.
var redactingLoggers = []redactingLogger{
	{"NewRedactor", func(w io.Writer) *slog.Logger {
		return slog.New(obs.NewRedactor(slog.NewJSONHandler(w, nil)))
	}},
	{"NewLogger", func(w io.Writer) *slog.Logger {
		return obs.NewLogger(w, obs.Options{})
	}},
}

// decodeLines splits log output into lines and decodes each line on its own as
// one JSON object. Every line, the last one included, must end in "\n".
func decodeLines(t *testing.T, out []byte) []map[string]any {
	t.Helper()
	if len(out) == 0 {
		return nil
	}
	if !bytes.HasSuffix(out, []byte("\n")) {
		t.Fatalf("log output does not end in a newline: %q", out)
	}
	var docs []map[string]any
	for line := range bytes.SplitSeq(bytes.TrimSuffix(out, []byte("\n")), []byte("\n")) {
		var doc map[string]any
		if err := json.Unmarshal(line, &doc); err != nil {
			t.Fatalf("log line is not one JSON object: %v\n%s", err, line)
		}
		docs = append(docs, doc)
	}
	return docs
}

// decodeLine decodes log output that must hold exactly one line.
func decodeLine(t *testing.T, out []byte) map[string]any {
	t.Helper()
	docs := decodeLines(t, out)
	if len(docs) != 1 {
		t.Fatalf("log output holds %d lines, want 1:\n%s", len(docs), out)
	}
	return docs[0]
}

// lookup follows path through nested JSON objects.
func lookup(doc map[string]any, path ...string) (any, bool) {
	var cur any = doc
	for _, name := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[name]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// member returns the value at path and fails the test when it is missing.
func member(t *testing.T, doc map[string]any, path ...string) any {
	t.Helper()
	v, ok := lookup(doc, path...)
	if !ok {
		t.Fatalf("the line has no member %q: %v", strings.Join(path, "."), doc)
	}
	return v
}

// object returns the JSON object at path and fails the test when the member
// is missing or is not an object.
func object(t *testing.T, doc map[string]any, path ...string) map[string]any {
	t.Helper()
	obj, ok := member(t, doc, path...).(map[string]any)
	if !ok {
		t.Fatalf("the member %q is not an object: %v", strings.Join(path, "."), doc)
	}
	return obj
}

// checkMember asserts that the member at path exists and equals want. Decoded
// JSON numbers are float64.
func checkMember(t *testing.T, doc map[string]any, want any, path ...string) {
	t.Helper()
	got, ok := lookup(doc, path...)
	if !ok {
		t.Errorf("the line has no member %q: %v", strings.Join(path, "."), doc)
		return
	}
	if got != want {
		t.Errorf("member %q = %#v, want %#v", strings.Join(path, "."), got, want)
	}
}

// checkKeys asserts that obj has exactly the members named in want.
func checkKeys(t *testing.T, what string, obj map[string]any, want ...string) {
	t.Helper()
	got := make([]string, 0, len(obj))
	for k := range obj {
		got = append(got, k)
	}
	slices.Sort(got)
	want = slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("%s has the members %q, want exactly %q", what, got, want)
	}
}

// textFields splits one line of key=value pairs, as a text logger writes it.
// It understands values without spaces only, which is all these tests log in
// text format.
func textFields(t *testing.T, line string) map[string]string {
	t.Helper()
	if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
		t.Fatalf("text output is not exactly one line ending in a newline: %q", line)
	}
	fields := map[string]string{}
	for pair := range strings.FieldsSeq(line) {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			t.Fatalf("text line has the token %q without '=': %q", pair, line)
		}
		if _, dup := fields[key]; dup {
			t.Fatalf("text line repeats the key %q: %q", key, line)
		}
		fields[key] = value
	}
	return fields
}

// recordingWriter is an io.Writer that keeps every Write argument and notes
// whether two Write calls ever overlapped. It needs no caller-side locking.
type recordingWriter struct {
	active     atomic.Int32
	overlapped atomic.Bool

	mu     sync.Mutex
	writes [][]byte
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	if w.active.Add(1) != 1 {
		w.overlapped.Store(true)
	}
	// Yield inside the call, so that a second Write that is not serialised
	// with this one gets the chance to enter while this one is active.
	runtime.Gosched()
	w.mu.Lock()
	w.writes = append(w.writes, bytes.Clone(p))
	w.mu.Unlock()
	w.active.Add(-1)
	return len(p), nil
}

// Writes returns a copy of the recorded Write arguments, in call order.
func (w *recordingWriter) Writes() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.writes)
}

// Overlapped reports whether two Write calls were ever active at once.
func (w *recordingWriter) Overlapped() bool { return w.overlapped.Load() }

// recordingSink is a SpanSink that keeps the spans and contexts it receives.
// It is safe for concurrent use.
type recordingSink struct {
	mu    sync.Mutex
	spans []obs.Span
	ctxs  []context.Context

	// fail gives the error of the call with that index, counted from 0. A
	// nil fail means the sink never fails.
	fail func(call int) error
	// onRecord is called inside RecordSpan, once the span is recorded.
	onRecord func(ctx context.Context, s obs.Span)
}

func (k *recordingSink) RecordSpan(ctx context.Context, s obs.Span) error {
	k.mu.Lock()
	call := len(k.spans)
	k.spans = append(k.spans, s)
	k.ctxs = append(k.ctxs, ctx)
	fail, onRecord := k.fail, k.onRecord
	k.mu.Unlock()
	if onRecord != nil {
		onRecord(ctx, s)
	}
	if fail != nil {
		return fail(call)
	}
	return nil
}

// Spans returns a copy of the recorded spans, in the order of their arrival.
func (k *recordingSink) Spans() []obs.Span {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.spans)
}

// Contexts returns the contexts of the calls, in the order of their arrival.
func (k *recordingSink) Contexts() []context.Context {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.ctxs)
}

// Len returns the number of RecordSpan calls so far.
func (k *recordingSink) Len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.spans)
}

// alwaysFail returns a fail function that answers every call with err.
func alwaysFail(err error) func(int) error {
	return func(int) error { return err }
}

// fakeClock is a clock whose time the test sets and which counts its calls.
// It is safe for concurrent use.
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	calls int
}

// newFakeClock returns a clock that stands at a fixed instant.
func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, time.November, 30, 9, 0, 0, 0, time.UTC)}
}

// Now is the function handed to obs.NewTracer. Every call is counted.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.now
}

// Time returns the current time of the clock without counting a call.
func (c *fakeClock) Time() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Calls returns how often Now was called.
func (c *fakeClock) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}
