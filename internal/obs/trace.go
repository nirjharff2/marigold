package obs

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
	"uuid"
)

// traceKey is the context key of the trace id, a string.
type traceKey struct{}

// spanKey is the context key of the innermost span, an *ActiveSpan.
type spanKey struct{}

// NewTraceID returns a new trace id: the canonical 36-character text form of a
// version 7 UUID.
func NewTraceID() string {
	return uuid.NewV7().String()
}

// WithTrace returns a context derived from ctx that carries traceID. The id is
// stored as given, without validation.
func WithTrace(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, traceKey{}, traceID)
}

// TraceID returns the trace id carried by ctx, or "" when it carries none.
func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(traceKey{}).(string)
	return id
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
type Tracer struct {
	sink SpanSink
	log  *slog.Logger
	now  func() time.Time

	sinkFailed atomic.Bool // set by the first sink failure, the only one that is logged
}

// ActiveSpan is a span that has started and not yet ended. Its methods are safe
// for concurrent use. Obtain one from Tracer.Start.
type ActiveSpan struct {
	tracer *Tracer
	ctx    context.Context // the context that Start returned; the sink gets it without its cancellation

	mu    sync.Mutex
	ended bool // guarded by mu
	// span holds what Start and the setters recorded. Start writes TraceID,
	// SpanID, ParentID, Kind, Name and Start before the span is shared, and
	// nothing writes them again, so they are read without mu. The fields
	// that the setters write are guarded by mu. Duration and Err are set on
	// the copy that End hands to the sink.
	span Span
}

// NewTracer returns a tracer that sends finished spans to sink, reports the first
// sink failure to log and reads time from now. A nil sink discards spans, a nil
// log disables the report, a nil now means time.Now.
func NewTracer(sink SpanSink, log *slog.Logger, now func() time.Time) *Tracer {
	if now == nil {
		now = time.Now
	}
	return &Tracer{sink: sink, log: log, now: now}
}

// Start begins a span of the given kind and name. The span is a child of the span
// held by ctx, if any, and belongs to the trace of ctx, or to a new trace when ctx
// has none. The returned context holds the new span and its trace id.
func (t *Tracer) Start(ctx context.Context, kind, name string) (context.Context, *ActiveSpan) {
	s := &ActiveSpan{tracer: t}
	s.span.Kind, s.span.Name = kind, name
	s.span.TraceID = TraceID(ctx)
	if s.span.TraceID == "" {
		s.span.TraceID = NewTraceID()
		ctx = WithTrace(ctx, s.span.TraceID)
	}
	s.span.SpanID = uuid.NewV7()
	if parent, ok := ctx.Value(spanKey{}).(*ActiveSpan); ok {
		s.span.ParentID = parent.span.SpanID
	}
	s.span.Start = t.now()
	s.ctx = context.WithValue(ctx, spanKey{}, s)
	return s.ctx, s
}

// SetModel records the model and its usage on the span: tokens in, out and read
// from cache, and the cost in US dollars. The last call wins. It does nothing
// after End.
func (s *ActiveSpan) SetModel(model string, in, out, cached int, costUSD float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.span.Model = model
	s.span.TokensIn, s.span.TokensOut, s.span.TokensCached = in, out, cached
	s.span.CostUSD = costUSD
}

// SetAttr sets one attribute of the span. The last value of a key wins. Values
// are fact keys, ids and names, never fact values. It does nothing after End.
func (s *ActiveSpan) SetAttr(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if s.span.Attrs == nil {
		s.span.Attrs = make(map[string]string)
	}
	s.span.Attrs[key] = value
}

// End finishes the span: it takes the duration from the tracer's clock, stores the
// text of err (nothing for nil) and sends the span to the sink before it returns.
// Only the first call has an effect. It never fails the caller: a sink error is
// logged once per Tracer and dropped.
func (s *ActiveSpan) End(err error) {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	// The setters do nothing from here on, so the copy and its Attrs map
	// belong to this call. The clock and the sink run without the lock.
	span := s.span
	s.mu.Unlock()

	t := s.tracer
	end := t.now() // read once per span, with or without a sink
	if t.sink == nil {
		return
	}
	span.Duration = end.Sub(span.Start)
	if err != nil {
		span.Err = err.Error()
	}
	// A span is recorded even when the work it measured was cancelled.
	ctx := context.WithoutCancel(s.ctx)
	if err := t.sink.RecordSpan(ctx, span); err != nil && t.log != nil && t.sinkFailed.CompareAndSwap(false, true) {
		t.log.LogAttrs(ctx, slog.LevelWarn, "span sink failed", slog.String("error", err.Error()))
	}
}
