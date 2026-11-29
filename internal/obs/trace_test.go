package obs_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"marigold/internal/obs"
)

// traceIDPattern is the canonical text form of a version 7 UUID.
var traceIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// tenantKey is a context key of the tests.
type tenantKey struct{}

// checkSpanID asserts that id is a version 7 UUID and not the zero UUID.
func checkSpanID(t *testing.T, what string, id uuid.UUID) {
	t.Helper()
	if id == (uuid.UUID{}) {
		t.Errorf("%s is the zero UUID", what)
		return
	}
	if !traceIDPattern.MatchString(id.String()) {
		t.Errorf("%s = %s, want a version 7 UUID", what, id)
	}
}

// spanNamed returns the recorded span with the given name.
func spanNamed(t *testing.T, spans []obs.Span, name string) obs.Span {
	t.Helper()
	var found []obs.Span
	for _, s := range spans {
		if s.Name == name {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the sink holds %d spans named %q, want 1", len(found), name)
	}
	return found[0]
}

// goroutineID returns the id of the calling goroutine, read from the first
// line of its stack trace ("goroutine 18 [running]:"). It returns 0 when that
// line has another form.
func goroutineID() int64 {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	var id int64
	if _, err := fmt.Sscanf(string(buf), "goroutine %d ", &id); err != nil {
		return 0
	}
	return id
}

// AC-00-17: NewTraceID returns distinct strings, each the canonical
// 36-character text form of a version 7 UUID.
func TestNewTraceIDReturnsDistinctCanonicalUUIDv7Strings(t *testing.T) {
	first, second := obs.NewTraceID(), obs.NewTraceID()
	if first == second {
		t.Errorf("two calls of NewTraceID returned the same string %q", first)
	}
	seen := map[string]bool{}
	for range 1000 {
		id := obs.NewTraceID()
		if len(id) != 36 || !traceIDPattern.MatchString(id) {
			t.Fatalf("NewTraceID() = %q, want 36 characters matching %s", id, traceIDPattern)
		}
		if seen[id] {
			t.Fatalf("NewTraceID returned %q twice", id)
		}
		seen[id] = true
	}
}

// AC-00-17: TraceID returns what the innermost WithTrace stored, for every
// string and without validation, and "" for a context without a trace id.
func TestTraceIDReturnsWhatTheInnermostWithTraceStored(t *testing.T) {
	base := t.Context()
	if got := obs.TraceID(context.Background()); got != "" {
		t.Errorf("TraceID(context.Background()) = %q, want \"\"", got)
	}
	if got := obs.TraceID(base); got != "" {
		t.Errorf("TraceID of a context without a trace id = %q, want \"\"", got)
	}

	ids := []string{
		"req-123",
		"01a22874-754d-7262-86eb-1654ef8115be",
		"not a uuid at all",
		" padded ",
		"line\nbreak",
		"বিয়ে-৪২",
		strings.Repeat("x", 4096),
	}
	for _, id := range ids {
		if got := obs.TraceID(obs.WithTrace(base, id)); got != id {
			t.Errorf("TraceID(WithTrace(ctx, %q)) = %q, want the id as given", id, got)
		}
	}

	outer := obs.WithTrace(base, "outer")
	inner := obs.WithTrace(outer, "inner")
	if got := obs.TraceID(inner); got != "inner" {
		t.Errorf("TraceID of nested WithTrace = %q, want the innermost id %q", got, "inner")
	}
	if got := obs.TraceID(outer); got != "outer" {
		t.Errorf("TraceID of the outer context = %q after deriving from it, want %q", got, "outer")
	}
	if got := obs.TraceID(base); got != "" {
		t.Errorf("TraceID of the base context = %q after deriving from it, want \"\"", got)
	}
	if got := obs.TraceID(obs.WithTrace(outer, "")); got != "" {
		t.Errorf("TraceID(WithTrace(traced, \"\")) = %q, want \"\": an empty id reads as no trace id", got)
	}
}

// AC-00-17: WithTrace returns a context derived from its argument: it keeps
// the values and the cancellation of its parent.
func TestWithTraceDerivesFromItsParent(t *testing.T) {
	parent, cancel := context.WithCancel(context.WithValue(t.Context(), tenantKey{}, "tenant-7"))
	defer cancel()
	ctx := obs.WithTrace(parent, "run-42")

	if got := ctx.Value(tenantKey{}); got != "tenant-7" {
		t.Errorf("the traced context lost a value of its parent: got %v", got)
	}
	if err := ctx.Err(); err != nil {
		t.Errorf("the traced context has the error %v before its parent is cancelled", err)
	}
	cancel()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("the traced context has the error %v after its parent was cancelled, want context.Canceled", err)
	}
	if got := obs.TraceID(ctx); got != "run-42" {
		t.Errorf("TraceID = %q after cancellation, want %q", got, "run-42")
	}
}

// AC-00-17: a span takes the trace id of its context, and the context that
// Start returns carries it.
func TestSpanTakesTheTraceIDOfItsContext(t *testing.T) {
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)

	ctx, span := tr.Start(obs.WithTrace(t.Context(), "run-42"), "job", "render")
	if got := obs.TraceID(ctx); got != "run-42" {
		t.Errorf("the context returned by Start has the trace id %q, want %q", got, "run-42")
	}
	childCtx, child := tr.Start(ctx, "node", "typeset")
	if got := obs.TraceID(childCtx); got != "run-42" {
		t.Errorf("the context of the child has the trace id %q, want %q", got, "run-42")
	}
	child.End(nil)
	span.End(nil)

	spans := sink.Spans()
	if len(spans) != 2 {
		t.Fatalf("the sink holds %d spans, want 2", len(spans))
	}
	for _, s := range spans {
		if s.TraceID != "run-42" {
			t.Errorf("span %q has the trace id %q, want %q", s.Name, s.TraceID, "run-42")
		}
	}
}

// AC-00-17: a root span whose context has no trace id, or an empty one,
// generates a version 7 UUID that the returned context carries, that its
// children share, and that differs between unrelated roots.
func TestRootSpanWithoutATraceIDStartsANewTrace(t *testing.T) {
	parents := []struct {
		name string
		ctx  func(t *testing.T) context.Context
	}{
		{"no trace id", func(t *testing.T) context.Context { return t.Context() }},
		{"an empty trace id", func(t *testing.T) context.Context { return obs.WithTrace(t.Context(), "") }},
	}
	for _, p := range parents {
		t.Run(p.name, func(t *testing.T) {
			sink := &recordingSink{}
			tr := obs.NewTracer(sink, nil, newFakeClock().Now)

			ctx, root := tr.Start(p.ctx(t), "http", "POST /v1/cards")
			id := obs.TraceID(ctx)
			if !traceIDPattern.MatchString(id) {
				t.Fatalf("the context returned by Start has the trace id %q, want a new version 7 UUID", id)
			}
			childCtx, child := tr.Start(ctx, "node", "layout")
			if got := obs.TraceID(childCtx); got != id {
				t.Errorf("the context of the child has the trace id %q, want that of the root, %q", got, id)
			}
			child.End(nil)
			root.End(nil)

			otherCtx, other := tr.Start(p.ctx(t), "http", "GET /v1/cards")
			other.End(nil)
			if otherID := obs.TraceID(otherCtx); otherID == id || !traceIDPattern.MatchString(otherID) {
				t.Errorf("an unrelated root span has the trace id %q, want a new one that differs from %q", otherID, id)
			}

			spans := sink.Spans()
			if len(spans) != 3 {
				t.Fatalf("the sink holds %d spans, want 3", len(spans))
			}
			if got := spanNamed(t, spans, "layout").TraceID; got != id {
				t.Errorf("the child span has the trace id %q, want %q", got, id)
			}
			if got := spanNamed(t, spans, "POST /v1/cards").TraceID; got != id {
				t.Errorf("the root span has the trace id %q, want that of its context, %q", got, id)
			}
			if got := spanNamed(t, spans, "GET /v1/cards").TraceID; got != obs.TraceID(otherCtx) {
				t.Errorf("the other root span has the trace id %q, want that of its context, %q", got, obs.TraceID(otherCtx))
			}
		})
	}
}

// AC-00-5: a span records its kind, name, model usage, attributes, error text,
// parent, start and a duration taken from the injected clock.
func TestSpanRecordsWhatWasSetAndTheDurationOfTheClock(t *testing.T) {
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)

	parentStart := clock.Time()
	ctx, parent := tr.Start(t.Context(), "node", "typeset")
	clock.Advance(3 * time.Second)

	childStart := clock.Time()
	_, child := tr.Start(ctx, "model", "draft-copy")
	child.SetModel("marigold-large", 1200, 340, 800, 0.0125)
	child.SetAttr("fact", "fact:bride")
	child.SetAttr("attempt", "1")
	child.SetAttr("attempt", "2")
	clock.Advance(1500 * time.Millisecond)
	child.End(errors.New("provider: rate limited"))

	clock.Advance(250 * time.Millisecond)
	parent.End(nil)

	spans := sink.Spans()
	if len(spans) != 2 {
		t.Fatalf("the sink holds %d spans, want 2", len(spans))
	}
	gotChild, gotParent := spans[0], spans[1]

	if gotChild.Kind != "model" || gotChild.Name != "draft-copy" {
		t.Errorf("child: kind %q and name %q, want model and draft-copy", gotChild.Kind, gotChild.Name)
	}
	if gotChild.Model != "marigold-large" {
		t.Errorf("child: Model = %q, want %q", gotChild.Model, "marigold-large")
	}
	if gotChild.TokensIn != 1200 || gotChild.TokensOut != 340 || gotChild.TokensCached != 800 {
		t.Errorf("child: tokens in/out/cached = %d/%d/%d, want 1200/340/800", gotChild.TokensIn, gotChild.TokensOut, gotChild.TokensCached)
	}
	if gotChild.CostUSD != 0.0125 {
		t.Errorf("child: CostUSD = %v, want 0.0125", gotChild.CostUSD)
	}
	if len(gotChild.Attrs) != 2 || gotChild.Attrs["fact"] != "fact:bride" || gotChild.Attrs["attempt"] != "2" {
		t.Errorf("child: Attrs = %v, want fact=fact:bride and attempt=2", gotChild.Attrs)
	}
	if gotChild.Err != "provider: rate limited" {
		t.Errorf("child: Err = %q, want the text of the error given to End", gotChild.Err)
	}
	if !gotChild.Start.Equal(childStart) {
		t.Errorf("child: Start = %v, want the clock at Start, %v", gotChild.Start, childStart)
	}
	if gotChild.Duration != 1500*time.Millisecond {
		t.Errorf("child: Duration = %v, want 1.5s", gotChild.Duration)
	}
	checkSpanID(t, "child: SpanID", gotChild.SpanID)

	if gotParent.Kind != "node" || gotParent.Name != "typeset" {
		t.Errorf("parent: kind %q and name %q, want node and typeset", gotParent.Kind, gotParent.Name)
	}
	if gotParent.Err != "" {
		t.Errorf("parent: Err = %q, want \"\" for End(nil)", gotParent.Err)
	}
	if !gotParent.Start.Equal(parentStart) {
		t.Errorf("parent: Start = %v, want the clock at Start, %v", gotParent.Start, parentStart)
	}
	if want := 4750 * time.Millisecond; gotParent.Duration != want {
		t.Errorf("parent: Duration = %v, want %v", gotParent.Duration, want)
	}
	checkSpanID(t, "parent: SpanID", gotParent.SpanID)

	if gotParent.ParentID != (uuid.UUID{}) {
		t.Errorf("parent: ParentID = %s, want the zero UUID of a root span", gotParent.ParentID)
	}
	if gotChild.ParentID != gotParent.SpanID {
		t.Errorf("child: ParentID = %s, want the SpanID of the parent, %s", gotChild.ParentID, gotParent.SpanID)
	}
	if gotChild.SpanID == gotParent.SpanID {
		t.Errorf("child and parent share the SpanID %s", gotChild.SpanID)
	}
	if gotChild.TraceID == "" || gotChild.TraceID != gotParent.TraceID {
		t.Errorf("child and parent have the trace ids %q and %q, want one shared id", gotChild.TraceID, gotParent.TraceID)
	}
}

// AC-00-5: fields that were never set are zero, and Attrs holds exactly the
// pairs that were set.
func TestSpanFieldsThatWereNeverSetAreZero(t *testing.T) {
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)

	_, bare := tr.Start(t.Context(), "gate", "G2")
	bare.End(nil)
	_, tagged := tr.Start(t.Context(), "tool", "search_motifs")
	tagged.SetAttr("pack", "bengal-floral")
	tagged.End(nil)

	spans := sink.Spans()
	if len(spans) != 2 {
		t.Fatalf("the sink holds %d spans, want 2", len(spans))
	}
	for _, s := range spans {
		if s.Model != "" || s.TokensIn != 0 || s.TokensOut != 0 || s.TokensCached != 0 || s.CostUSD != 0 {
			t.Errorf("span %q: model fields %q %d/%d/%d %v, want all zero", s.Name, s.Model, s.TokensIn, s.TokensOut, s.TokensCached, s.CostUSD)
		}
		if s.Err != "" {
			t.Errorf("span %q: Err = %q, want \"\"", s.Name, s.Err)
		}
		if s.Duration != 0 {
			t.Errorf("span %q: Duration = %v, want 0: the clock did not move", s.Name, s.Duration)
		}
		if s.ParentID != (uuid.UUID{}) {
			t.Errorf("span %q: ParentID = %s, want the zero UUID", s.Name, s.ParentID)
		}
	}
	if n := len(spans[0].Attrs); n != 0 {
		t.Errorf("a span without attributes has %d of them: %v", n, spans[0].Attrs)
	}
	if got := spans[1].Attrs; len(got) != 1 || got["pack"] != "bengal-floral" {
		t.Errorf("Attrs = %v, want exactly pack=bengal-floral", got)
	}
}

// AC-00-5: SetModel sets the five model fields together and a later call
// replaces all five; SetAttr keeps the last value of a key.
func TestSetModelAndSetAttrKeepTheLastCall(t *testing.T) {
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)

	_, replaced := tr.Start(t.Context(), "model", "replaced")
	replaced.SetModel("model-a", 10, 20, 30, 0.5)
	replaced.SetModel("model-b", 1, 2, 3, 0.25)
	replaced.SetAttr("attempt", "1")
	replaced.SetAttr("fact", "fact:groom")
	replaced.SetAttr("attempt", "2")
	replaced.SetAttr("attempt", "3")
	replaced.End(nil)

	_, cleared := tr.Start(t.Context(), "model", "cleared")
	cleared.SetModel("model-a", 10, 20, 30, 0.5)
	cleared.SetModel("", 0, 0, 0, 0)
	cleared.End(nil)

	spans := sink.Spans()
	got := spanNamed(t, spans, "replaced")
	if got.Model != "model-b" || got.TokensIn != 1 || got.TokensOut != 2 || got.TokensCached != 3 || got.CostUSD != 0.25 {
		t.Errorf("after two SetModel calls: %q %d/%d/%d %v, want model-b 1/2/3 0.25", got.Model, got.TokensIn, got.TokensOut, got.TokensCached, got.CostUSD)
	}
	if len(got.Attrs) != 2 || got.Attrs["attempt"] != "3" || got.Attrs["fact"] != "fact:groom" {
		t.Errorf("Attrs = %v, want attempt=3 and fact=fact:groom", got.Attrs)
	}
	got = spanNamed(t, spans, "cleared")
	if got.Model != "" || got.TokensIn != 0 || got.TokensOut != 0 || got.TokensCached != 0 || got.CostUSD != 0 {
		t.Errorf("after SetModel with zero values: %q %d/%d/%d %v, want all five replaced by zero", got.Model, got.TokensIn, got.TokensOut, got.TokensCached, got.CostUSD)
	}
}

// AC-00-5: kind and name are stored verbatim and unvalidated.
func TestSpanKindAndNameAreStoredVerbatim(t *testing.T) {
	tests := []struct{ kind, name string }{
		{"model", "draft-copy"},
		{"tool", "search_motifs"},
		{"gate", "G7"},
		{"node", "typeset"},
		{"job", "render"},
		{"http", "POST /v1/threads/{tid}/runs"},
		{"", ""},
		{"not-a-kind", "  padded name "},
		{"MODEL", "নকশা"},
	}
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)
	for _, tc := range tests {
		_, span := tr.Start(t.Context(), tc.kind, tc.name)
		span.End(nil)
	}
	spans := sink.Spans()
	if len(spans) != len(tests) {
		t.Fatalf("the sink holds %d spans, want %d", len(spans), len(tests))
	}
	for i, tc := range tests {
		if spans[i].Kind != tc.kind || spans[i].Name != tc.name {
			t.Errorf("span %d: kind %q and name %q, want %q and %q", i, spans[i].Kind, spans[i].Name, tc.kind, tc.name)
		}
	}
}

// AC-00-5: End stores "" for a nil error and the text of the error otherwise.
func TestEndStoresTheTextOfTheError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"a plain error", errors.New("provider: rate limited"), "provider: rate limited"},
		{"a wrapped error", fmt.Errorf("call model: %w", context.DeadlineExceeded), "call model: context deadline exceeded"},
		{"joined errors", errors.Join(errors.New("first"), errors.New("second")), "first\nsecond"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			tr := obs.NewTracer(sink, nil, newFakeClock().Now)
			_, span := tr.Start(t.Context(), "tool", "lookup")
			span.End(tc.err)
			spans := sink.Spans()
			if len(spans) != 1 {
				t.Fatalf("the sink holds %d spans, want 1", len(spans))
			}
			if spans[0].Err != tc.want {
				t.Errorf("Err = %q, want %q", spans[0].Err, tc.want)
			}
		})
	}
}

// AC-00-5: the parent of a span is the innermost span of the context given to
// Start. The link does not depend on which Tracer started the parent or on
// whether the parent has ended, and a context without a span gives a root.
func TestSpanParentIsTheInnermostSpanOfTheContext(t *testing.T) {
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)
	other := obs.NewTracer(sink, nil, clock.Now)

	rootCtx, root := tr.Start(t.Context(), "job", "root")
	aCtx, a := tr.Start(rootCtx, "node", "a")
	_, a1 := tr.Start(aCtx, "tool", "a1")
	_, b := tr.Start(rootCtx, "node", "b")
	_, c := other.Start(aCtx, "model", "c")
	a.End(nil)
	_, late := tr.Start(aCtx, "tool", "late")
	_, plain := tr.Start(t.Context(), "job", "plain")
	for _, s := range []*obs.ActiveSpan{a1, b, c, late, plain, root} {
		s.End(nil)
	}

	spans := sink.Spans()
	if len(spans) != 7 {
		t.Fatalf("the sink holds %d spans, want 7", len(spans))
	}
	rootSpan, aSpan := spanNamed(t, spans, "root"), spanNamed(t, spans, "a")
	parents := []struct {
		name   string
		parent uuid.UUID
		why    string
	}{
		{"root", uuid.UUID{}, "its context holds no span"},
		{"plain", uuid.UUID{}, "its context holds no span"},
		{"a", rootSpan.SpanID, "it was started from the context of root"},
		{"b", rootSpan.SpanID, "it was started from the context of root, not from that of its sibling"},
		{"a1", aSpan.SpanID, "the innermost span of its context is a"},
		{"c", aSpan.SpanID, "another Tracer started it from the context of a"},
		{"late", aSpan.SpanID, "it was started from the context of a after a had ended"},
	}
	ids := map[uuid.UUID]string{}
	for _, p := range parents {
		s := spanNamed(t, spans, p.name)
		if s.ParentID != p.parent {
			t.Errorf("span %q: ParentID = %s, want %s: %s", p.name, s.ParentID, p.parent, p.why)
		}
		checkSpanID(t, "SpanID of "+p.name, s.SpanID)
		if prev, dup := ids[s.SpanID]; dup {
			t.Errorf("spans %q and %q share the SpanID %s", prev, p.name, s.SpanID)
		}
		ids[s.SpanID] = p.name
		if p.name != "plain" && s.TraceID != rootSpan.TraceID {
			t.Errorf("span %q: TraceID = %q, want that of the root, %q", p.name, s.TraceID, rootSpan.TraceID)
		}
	}
}

// AC-00-5: Start returns a context derived from its argument, with the same
// values, deadline and cancellation, and a span that is not nil.
func TestStartReturnsAContextDerivedFromItsArgument(t *testing.T) {
	deadline := time.Now().Add(time.Hour)
	parent, cancel := context.WithDeadline(context.WithValue(t.Context(), tenantKey{}, "tenant-7"), deadline)
	defer cancel()
	tr := obs.NewTracer(&recordingSink{}, nil, newFakeClock().Now)

	ctx, span := tr.Start(parent, "http", "GET /v1/cards")
	if span == nil {
		t.Fatal("Start returned a nil span")
	}
	if got := ctx.Value(tenantKey{}); got != "tenant-7" {
		t.Errorf("the context returned by Start lost a value of its parent: got %v", got)
	}
	if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
		t.Errorf("the context returned by Start has the deadline %v (set: %v), want %v", got, ok, deadline)
	}
	if err := ctx.Err(); err != nil {
		t.Errorf("the context returned by Start has the error %v before its parent is cancelled", err)
	}
	cancel()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("the context returned by Start has the error %v after its parent was cancelled, want context.Canceled", err)
	}
	span.End(nil)
}

// AC-00-5: a sink that returns an error does not panic and does not fail the
// caller: End returns normally, the spans were handed over, and the Tracer
// keeps working.
func TestEndReturnsNormallyWhenTheSinkFails(t *testing.T) {
	sink := &recordingSink{fail: alwaysFail(errors.New("store: connection refused"))}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)

	ctx, parent := tr.Start(t.Context(), "job", "render")
	_, child := tr.Start(ctx, "tool", "upload")
	child.End(errors.New("upload: timeout"))
	parent.End(nil)
	_, again := tr.Start(t.Context(), "job", "retry")
	again.End(nil)

	spans := sink.Spans()
	if len(spans) != 3 {
		t.Fatalf("the failing sink was called %d times, want 3", len(spans))
	}
	if got := spanNamed(t, spans, "upload"); got.Err != "upload: timeout" || got.ParentID != spanNamed(t, spans, "render").SpanID {
		t.Errorf("the span handed to a failing sink is incomplete: %+v", got)
	}
}

// AC-00-18: only the first End has an effect: a second End records nothing and
// changes nothing.
func TestEndTwiceRecordsTheSpanOnce(t *testing.T) {
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)

	_, span := tr.Start(t.Context(), "tool", "lookup")
	clock.Advance(time.Second)
	span.End(errors.New("first"))
	clock.Advance(time.Minute)
	span.End(nil)
	span.End(errors.New("third"))

	spans := sink.Spans()
	if len(spans) != 1 {
		t.Fatalf("the sink holds %d spans after three End calls, want 1", len(spans))
	}
	if spans[0].Err != "first" || spans[0].Duration != time.Second {
		t.Errorf("the recorded span has Err %q and Duration %v, want those of the first End: \"first\" and 1s", spans[0].Err, spans[0].Duration)
	}
}

// AC-00-18: SetModel and SetAttr after End do nothing: the recorded span and
// the sink stay as they were.
func TestSettersAfterEndChangeNothing(t *testing.T) {
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)

	_, span := tr.Start(t.Context(), "model", "draft-copy")
	span.SetModel("model-a", 10, 20, 30, 0.5)
	span.SetAttr("attempt", "1")
	span.End(nil)

	span.SetModel("model-b", 1, 2, 3, 0.25)
	span.SetAttr("attempt", "2")
	span.SetAttr("late", "yes")
	span.End(errors.New("late"))

	spans := sink.Spans()
	if len(spans) != 1 {
		t.Fatalf("the sink holds %d spans, want 1", len(spans))
	}
	got := spans[0]
	if got.Model != "model-a" || got.TokensIn != 10 || got.TokensOut != 20 || got.TokensCached != 30 || got.CostUSD != 0.5 {
		t.Errorf("SetModel after End changed the recorded span: %q %d/%d/%d %v", got.Model, got.TokensIn, got.TokensOut, got.TokensCached, got.CostUSD)
	}
	if len(got.Attrs) != 1 || got.Attrs["attempt"] != "1" {
		t.Errorf("SetAttr after End changed the recorded span: Attrs = %v, want exactly attempt=1", got.Attrs)
	}
	if got.Err != "" {
		t.Errorf("a second End changed the recorded span: Err = %q", got.Err)
	}
}

// AC-00-18: a nil sink discards spans: Start, the setters and End return
// normally, nothing is recorded and nothing is logged; the context still
// carries the trace and the span.
func TestNilSinkDiscardsSpans(t *testing.T) {
	t.Run("nil sink, logger and clock", func(t *testing.T) {
		tr := obs.NewTracer(nil, nil, nil)
		ctx, span := tr.Start(t.Context(), "tool", "noop")
		if span == nil {
			t.Fatal("Start returned a nil span")
		}
		span.SetModel("model-a", 1, 2, 3, 0.5)
		span.SetAttr("attempt", "1")
		span.End(errors.New("boom"))
		span.End(nil)
		span.SetAttr("late", "yes")
		if !traceIDPattern.MatchString(obs.TraceID(ctx)) {
			t.Errorf("the context returned by Start has the trace id %q, want a new version 7 UUID", obs.TraceID(ctx))
		}
	})

	t.Run("nothing is logged", func(t *testing.T) {
		var buf bytes.Buffer
		log := obs.NewLogger(&buf, obs.Options{Level: slog.LevelDebug})
		tr := obs.NewTracer(nil, log, newFakeClock().Now)
		for range 3 {
			_, span := tr.Start(t.Context(), "job", "render")
			span.End(errors.New("boom"))
		}
		if buf.Len() != 0 {
			t.Errorf("a Tracer without a sink wrote to its logger:\n%s", buf.Bytes())
		}
	})

	t.Run("its span is still a parent", func(t *testing.T) {
		clock := newFakeClock()
		quiet := obs.NewTracer(nil, nil, clock.Now)
		ctx, parent := quiet.Start(t.Context(), "job", "unrecorded")
		parent.End(nil)

		sink := &recordingSink{}
		_, child := obs.NewTracer(sink, nil, clock.Now).Start(ctx, "node", "recorded")
		child.End(nil)
		spans := sink.Spans()
		if len(spans) != 1 {
			t.Fatalf("the sink holds %d spans, want 1", len(spans))
		}
		if spans[0].ParentID == (uuid.UUID{}) {
			t.Error("a span started from the context of an unrecorded span is a root, want a child")
		}
		if spans[0].TraceID != obs.TraceID(ctx) {
			t.Errorf("the child has the trace id %q, want that of its context, %q", spans[0].TraceID, obs.TraceID(ctx))
		}
	})
}

// AC-00-18: the sink receives the span once, on the goroutine that calls End
// and before End returns.
func TestSinkHoldsTheSpanWhenEndReturns(t *testing.T) {
	var returned atomic.Bool
	var calledLate atomic.Bool
	var sinkGoroutine atomic.Int64
	sink := &recordingSink{onRecord: func(context.Context, obs.Span) {
		if returned.Load() {
			calledLate.Store(true)
		}
		sinkGoroutine.Store(goroutineID())
	}}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)

	_, span := tr.Start(t.Context(), "job", "render")
	if n := sink.Len(); n != 0 {
		t.Fatalf("the sink holds %d spans before End, want 0", n)
	}
	span.End(nil)
	held := sink.Len()
	returned.Store(true)

	if held != 1 {
		t.Fatalf("the sink holds %d spans immediately after End returned, want 1", held)
	}
	if calledLate.Load() {
		t.Error("RecordSpan was called after End had returned")
	}
	switch me := goroutineID(); {
	case me == 0:
		t.Log("the runtime does not show goroutine ids in the expected form: the goroutine of RecordSpan is not checked")
	case sinkGoroutine.Load() != me:
		t.Errorf("RecordSpan ran on goroutine %d, want the goroutine that called End, %d", sinkGoroutine.Load(), me)
	}
}

// AC-00-18: the context handed to the sink carries the values and the trace id
// of the context that Start returned, including the span itself, but neither
// its cancellation nor its deadline.
func TestSinkContextIsNotCancelledAndCarriesTheTrace(t *testing.T) {
	sink := &recordingSink{}
	clock := newFakeClock()
	tr := obs.NewTracer(sink, nil, clock.Now)

	base := obs.WithTrace(context.WithValue(t.Context(), tenantKey{}, "tenant-7"), "run-42")
	parent, cancel := context.WithDeadline(base, time.Now().Add(time.Hour))
	defer cancel()
	ctx, span := tr.Start(parent, "job", "render")
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("the context returned by Start is not cancelled with its parent: %v", ctx.Err())
	}
	span.End(nil)

	ctxs, spans := sink.Contexts(), sink.Spans()
	if len(ctxs) != 1 {
		t.Fatalf("the sink was called %d times, want 1", len(ctxs))
	}
	got := ctxs[0]
	if err := got.Err(); err != nil {
		t.Errorf("the context of the sink has the error %v, want nil: the span must be recorded after a cancellation", err)
	}
	if deadline, ok := got.Deadline(); ok {
		t.Errorf("the context of the sink has the deadline %v, want none", deadline)
	}
	if v := got.Value(tenantKey{}); v != "tenant-7" {
		t.Errorf("the context of the sink lost a value: got %v, want tenant-7", v)
	}
	if id := obs.TraceID(got); id != "run-42" || spans[0].TraceID != "run-42" {
		t.Errorf("the context of the sink has the trace id %q and the span %q, want run-42 for both", id, spans[0].TraceID)
	}

	_, child := tr.Start(got, "node", "follow-up")
	child.End(nil)
	if follow := spanNamed(t, sink.Spans(), "follow-up"); follow.ParentID != spans[0].SpanID {
		t.Errorf("a span started from the context of the sink has the parent %s, want the recorded span %s", follow.ParentID, spans[0].SpanID)
	}
}

// AC-00-18: the clock is called exactly once by each Start and exactly once by
// the first End of each span, and nowhere else.
func TestClockIsReadOnceByStartAndOnceByTheFirstEnd(t *testing.T) {
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)
	if n := clock.Calls(); n != 0 {
		t.Fatalf("NewTracer called the clock %d times, want 0", n)
	}

	_, span := tr.Start(t.Context(), "model", "draft-copy")
	if n := clock.Calls(); n != 1 {
		t.Fatalf("after Start the clock was called %d times, want 1", n)
	}
	span.SetModel("model-a", 10, 20, 30, 0.5)
	span.SetAttr("attempt", "1")
	if n := clock.Calls(); n != 1 {
		t.Fatalf("after the setters the clock was called %d times, want 1", n)
	}
	span.End(nil)
	if n := clock.Calls(); n != 2 {
		t.Fatalf("after End the clock was called %d times, want 2", n)
	}
	span.End(errors.New("late"))
	span.SetAttr("late", "yes")
	span.SetModel("model-b", 1, 2, 3, 0.25)
	if n := clock.Calls(); n != 2 {
		t.Fatalf("after a second End and late setters the clock was called %d times, want 2", n)
	}

	ctx, parent := tr.Start(t.Context(), "job", "render")
	_, child := tr.Start(ctx, "node", "typeset")
	child.End(nil)
	parent.End(nil)
	if n := clock.Calls(); n != 6 {
		t.Errorf("after three spans the clock was called %d times, want 6", n)
	}

	quietClock := newFakeClock()
	_, quiet := obs.NewTracer(nil, nil, quietClock.Now).Start(t.Context(), "tool", "noop")
	quiet.End(nil)
	quiet.End(nil)
	if n := quietClock.Calls(); n != 2 {
		t.Errorf("a Tracer without a sink called the clock %d times for one span, want 2", n)
	}
}

// AC-00-18: a nil clock means time.Now: the span starts at the present time.
func TestNilClockMeansTimeNow(t *testing.T) {
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, nil)

	before := time.Now()
	_, span := tr.Start(t.Context(), "job", "render")
	span.End(nil)
	after := time.Now()

	spans := sink.Spans()
	if len(spans) != 1 {
		t.Fatalf("the sink holds %d spans, want 1", len(spans))
	}
	// A minute of slack keeps the test independent of clock adjustments.
	if s := spans[0].Start; s.Before(before.Add(-time.Minute)) || s.After(after.Add(time.Minute)) {
		t.Errorf("Start = %v, want the present time (between %v and %v)", s, before, after)
	}
	if d := spans[0].Duration; d < -time.Minute || d > time.Minute {
		t.Errorf("Duration = %v, want the time between Start and End", d)
	}
}

// AC-00-18: Tracer and ActiveSpan survive concurrent use: goroutines that
// start children from one parent context, set attributes on the shared parent
// and end each child twice leave one span per child and one for the parent.
func TestTracerAndSpansSurviveConcurrentUse(t *testing.T) {
	const children = 32
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)

	ctx, parent := tr.Start(t.Context(), "job", "render-batch")
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range children {
		wg.Go(func() {
			<-start
			_, child := tr.Start(ctx, "node", "page-"+strconv.Itoa(i))
			parent.SetAttr("page-"+strconv.Itoa(i), "started")
			parent.SetModel("model-a", i, i, i, float64(i))
			child.SetAttr("page", strconv.Itoa(i))
			child.End(nil)
			child.End(nil)
		})
	}
	close(start)
	wg.Wait()
	parent.End(nil)

	spans := sink.Spans()
	if len(spans) != children+1 {
		t.Fatalf("the sink holds %d spans, want %d", len(spans), children+1)
	}
	got := spans[children]
	if got.Name != "render-batch" {
		t.Fatalf("the last recorded span is %q, want the parent", got.Name)
	}
	if len(got.Attrs) != children {
		t.Errorf("the parent has %d attributes, want one per goroutine, %d", len(got.Attrs), children)
	}
	ids := map[uuid.UUID]bool{got.SpanID: true}
	for i := range children {
		child := spanNamed(t, spans, "page-"+strconv.Itoa(i))
		if child.ParentID != got.SpanID {
			t.Errorf("child %d: ParentID = %s, want the SpanID of the parent, %s", i, child.ParentID, got.SpanID)
		}
		if child.TraceID != got.TraceID {
			t.Errorf("child %d: TraceID = %q, want %q", i, child.TraceID, got.TraceID)
		}
		if child.Attrs["page"] != strconv.Itoa(i) {
			t.Errorf("child %d: Attrs = %v, want page=%d", i, child.Attrs, i)
		}
		if ids[child.SpanID] {
			t.Errorf("child %d: the SpanID %s is used twice", i, child.SpanID)
		}
		ids[child.SpanID] = true
	}
	if n := clock.Calls(); n != 2*(children+1) {
		t.Errorf("the clock was called %d times, want %d: once per Start and once per ended span", n, 2*(children+1))
	}
}

// AC-00-18: concurrent End calls on one span record it once.
func TestConcurrentEndRecordsTheSpanOnce(t *testing.T) {
	const callers = 32
	clock := newFakeClock()
	sink := &recordingSink{}
	tr := obs.NewTracer(sink, nil, clock.Now)

	_, span := tr.Start(t.Context(), "tool", "upload")
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			<-start
			span.SetAttr("caller", strconv.Itoa(i))
			span.End(fmt.Errorf("caller %d", i))
			span.SetModel("model-a", i, i, i, 0)
		})
	}
	close(start)
	wg.Wait()

	if n := sink.Len(); n != 1 {
		t.Errorf("the sink holds %d spans after %d concurrent End calls, want 1", n, callers)
	}
	if n := clock.Calls(); n != 2 {
		t.Errorf("the clock was called %d times, want 2: once by Start and once by the first End", n)
	}
}

// AC-00-19: however many spans fail to record, one Tracer writes exactly one
// log record about it: level WARN, message "span sink failed", an error
// attribute with the text of the sink's error, and the trace id of the span
// that failed first.
func TestSinkFailureIsLoggedOncePerTracer(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{})
	sink := &recordingSink{fail: alwaysFail(errors.New("store: connection refused"))}
	tr := obs.NewTracer(sink, log, newFakeClock().Now)

	var traceIDs []string
	for _, name := range []string{"first", "second", "third"} {
		ctx, span := tr.Start(t.Context(), "tool", name)
		traceIDs = append(traceIDs, obs.TraceID(ctx))
		span.End(nil)
	}

	if n := sink.Len(); n != 3 {
		t.Errorf("the sink was called %d times, want 3", n)
	}
	doc := decodeLine(t, buf.Bytes())
	checkMember(t, doc, "WARN", "level")
	checkMember(t, doc, "span sink failed", "msg")
	checkMember(t, doc, "store: connection refused", "error")
	checkMember(t, doc, traceIDs[0], "trace_id")
}

// AC-00-19: the one record is written for the first failure, not for the first
// span: spans recorded before it leave the log empty.
func TestSinkFailureIsLoggedForTheFirstFailingSpan(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{})
	sink := &recordingSink{fail: func(call int) error {
		if call == 0 {
			return nil
		}
		return fmt.Errorf("store: write %d refused", call)
	}}
	tr := obs.NewTracer(sink, log, newFakeClock().Now)

	_, first := tr.Start(t.Context(), "tool", "first")
	first.End(nil)
	if buf.Len() != 0 {
		t.Fatalf("a span that was recorded wrote to the log:\n%s", buf.Bytes())
	}
	secondCtx, second := tr.Start(obs.WithTrace(t.Context(), "run-42"), "tool", "second")
	second.End(nil)
	_, third := tr.Start(t.Context(), "tool", "third")
	third.End(nil)

	doc := decodeLine(t, buf.Bytes())
	checkMember(t, doc, "WARN", "level")
	checkMember(t, doc, "span sink failed", "msg")
	checkMember(t, doc, "store: write 1 refused", "error")
	checkMember(t, doc, obs.TraceID(secondCtx), "trace_id")
	checkMember(t, doc, "run-42", "trace_id")
}

// AC-00-19: with a nil logger a failing sink writes nothing and nothing
// panics; every span is still handed to the sink.
func TestSinkFailureWithANilLoggerIsDropped(t *testing.T) {
	sink := &recordingSink{fail: alwaysFail(errors.New("store: connection refused"))}
	tr := obs.NewTracer(sink, nil, newFakeClock().Now)
	for _, name := range []string{"first", "second", "third"} {
		_, span := tr.Start(t.Context(), "tool", name)
		span.End(errors.New("boom"))
	}
	if n := sink.Len(); n != 3 {
		t.Errorf("the sink was called %d times, want 3", n)
	}
}

// AC-00-19: the report is once per Tracer: two Tracers that share a logger
// write one record each.
func TestEachTracerLogsItsOwnFirstSinkFailure(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{})
	sink := &recordingSink{fail: alwaysFail(errors.New("store: connection refused"))}
	clock := newFakeClock()

	for range 2 {
		tr := obs.NewTracer(sink, log, clock.Now)
		for range 3 {
			_, span := tr.Start(t.Context(), "job", "render")
			span.End(nil)
		}
	}

	docs := decodeLines(t, buf.Bytes())
	if len(docs) != 2 {
		t.Fatalf("two Tracers with three failing spans each wrote %d records, want 2:\n%s", len(docs), buf.Bytes())
	}
	for _, doc := range docs {
		checkMember(t, doc, "span sink failed", "msg")
		checkMember(t, doc, "store: connection refused", "error")
	}
}

// AC-00-19: spans that fail to record on several goroutines at the same time
// still give exactly one log record.
func TestSinkFailuresFromManyGoroutinesAreLoggedOnce(t *testing.T) {
	const goroutines = 32
	w := &recordingWriter{}
	log := obs.NewLogger(w, obs.Options{})
	sink := &recordingSink{fail: alwaysFail(errors.New("store: connection refused"))}
	tr := obs.NewTracer(sink, log, newFakeClock().Now)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Go(func() {
			<-start
			_, span := tr.Start(t.Context(), "tool", "upload-"+strconv.Itoa(i))
			span.End(nil)
		})
	}
	close(start)
	wg.Wait()

	if n := sink.Len(); n != goroutines {
		t.Errorf("the sink was called %d times, want %d", n, goroutines)
	}
	writes := w.Writes()
	if len(writes) != 1 {
		t.Fatalf("%d failing spans wrote %d log records, want exactly 1", goroutines, len(writes))
	}
	doc := decodeLine(t, writes[0])
	checkMember(t, doc, "WARN", "level")
	checkMember(t, doc, "span sink failed", "msg")
	checkMember(t, doc, "store: connection refused", "error")
	if id, _ := doc["trace_id"].(string); !traceIDPattern.MatchString(id) {
		t.Errorf("the record has the trace id %q, want that of a failed span", id)
	}
}
