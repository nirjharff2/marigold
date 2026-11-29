package obs

import (
	"context"
	"log/slog"
	"time"
	"uuid"
)

// NewTraceID returns a new trace id: the canonical 36-character text form of a
// version 7 UUID.
func NewTraceID() string {
	panic("harness:stub phase-00")
}

// WithTrace returns a context derived from ctx that carries traceID. The id is
// stored as given, without validation.
func WithTrace(ctx context.Context, traceID string) context.Context {
	panic("harness:stub phase-00")
}

// TraceID returns the trace id carried by ctx, or "" when it carries none.
func TraceID(ctx context.Context) string {
	panic("harness:stub phase-00")
}

// Span is one finished unit of work, as it is handed to a SpanSink.
type Span struct {
	TraceID      string
	SpanID       uuid.UUID
	ParentID     uuid.UUID // zero for a root span
	Kind         string    // model | tool | gate | node | job | http
	Name         string
	Model        string
	TokensIn     int
	TokensOut    int
	TokensCached int
	CostUSD      float64
	Start        time.Time
	Duration     time.Duration
	Err          string
	Attrs        map[string]string
}

// SpanSink stores finished spans. RecordSpan is called once per span, possibly
// from several goroutines at the same time, so an implementation must be safe for
// concurrent use. A returned error is logged by the Tracer and otherwise ignored.
type SpanSink interface {
	RecordSpan(ctx context.Context, s Span) error
}

// Tracer starts spans and hands finished ones to its sink. It is safe for
// concurrent use. Obtain one from NewTracer.
type Tracer struct{}

// ActiveSpan is a span that has started and not yet ended. Its methods are safe
// for concurrent use. Obtain one from Tracer.Start.
type ActiveSpan struct{}

// NewTracer returns a tracer that sends finished spans to sink, reports the first
// sink failure to log and reads time from now. A nil sink discards spans, a nil
// log disables the report, a nil now means time.Now.
func NewTracer(sink SpanSink, log *slog.Logger, now func() time.Time) *Tracer {
	panic("harness:stub phase-00")
}

// Start begins a span of the given kind and name. The span is a child of the span
// held by ctx, if any, and belongs to the trace of ctx, or to a new trace when ctx
// has none. The returned context holds the new span and its trace id.
func (t *Tracer) Start(ctx context.Context, kind, name string) (context.Context, *ActiveSpan) {
	panic("harness:stub phase-00")
}

// SetModel records the model and its usage on the span: tokens in, out and read
// from cache, and the cost in US dollars. The last call wins. It does nothing
// after End.
func (s *ActiveSpan) SetModel(model string, in, out, cached int, costUSD float64) {
	panic("harness:stub phase-00")
}

// SetAttr sets one attribute of the span. The last value of a key wins. Values
// are fact keys, ids and names, never fact values. It does nothing after End.
func (s *ActiveSpan) SetAttr(key, value string) {
	panic("harness:stub phase-00")
}

// End finishes the span: it takes the duration from the tracer's clock, stores the
// text of err (nothing for nil) and sends the span to the sink before it returns.
// Only the first call has an effect. It never fails the caller: a sink error is
// logged once per Tracer and dropped.
func (s *ActiveSpan) End(err error) {
	panic("harness:stub phase-00")
}
