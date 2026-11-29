// Package obs is the observability core of Marigold: a structured logger that
// redacts secrets and personal data, trace ids and spans behind a SpanSink,
// expvar metrics and the pprof routes. It imports nothing else under internal/.
package obs

import (
	"context"
	"io"
	"log/slog"
	"slices"
)

// The members that NewLogger adds to a line.
const (
	serviceKey = "service"
	versionKey = "version"
	traceIDKey = "trace_id"
)

// Options configures NewLogger.
type Options struct {
	Level   slog.Leveler // minimum level; nil means slog.LevelInfo
	Format  string       // "json" or "text"; any value other than "text" means JSON
	Service string       // value of the "service" member of every line
	Version string       // value of the "version" member of every line
}

// NewLogger returns a logger that writes one line per record to w, as JSON or as
// text, with time, level, msg, service, version and, when the context of the call
// carries a trace id, trace_id. Every attribute passes through the redactor with
// the built-in deny list.
//
// Records below o.Level are dropped; the level is read again on every call.
// service, version and trace_id stay top-level members for loggers derived with
// With and WithGroup. The logger is safe for concurrent use and writes each
// record with exactly one Write call on w.
func NewLogger(w io.Writer, o Options) *slog.Logger {
	// The handlers of the standard library read the level on every call,
	// take a nil level for info, and write each record with one Write call
	// under a mutex that the handlers derived from them share.
	opts := &slog.HandlerOptions{Level: o.Level}
	var lines slog.Handler
	if o.Format == "text" {
		lines = slog.NewTextHandler(w, opts)
	} else {
		lines = slog.NewJSONHandler(w, opts)
	}
	lines = lines.WithAttrs([]slog.Attr{
		slog.String(serviceKey, o.Service),
		slog.String(versionKey, o.Version),
	})
	return slog.New(NewRedactor(&traceHandler{next: lines}))
}

// FactRef returns slog.String("fact", "fact:"+key): the way to log which fact was
// touched. It carries a key, never a value.
func FactRef(key string) slog.Attr {
	return slog.String("fact", "fact:"+key)
}

// traceHandler adds the trace id of the context to every record, as a
// top-level attribute.
//
// A handler of the standard library writes everything that follows WithGroup
// inside that group, where trace_id must not end up. So traceHandler keeps the
// open groups to itself: next only ever receives top-level attributes, and
// Handle passes the groups on as one group attribute behind trace_id.
type traceHandler struct {
	next   slog.Handler // holds the attributes added before the first group
	groups []openGroup  // outermost first; never written once the handler is built
}

// openGroup is a group opened with WithGroup, together with the attributes
// that WithAttrs added while it was the innermost one.
type openGroup struct {
	name  string
	attrs []slog.Attr
}

func (h *traceHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *traceHandler) Handle(ctx context.Context, r slog.Record) error {
	id := TraceID(ctx)
	if id == "" && len(h.groups) == 0 {
		return h.next.Handle(ctx, r)
	}
	var inline [8]slog.Attr // room for most records, so that they cost no allocation
	attrs := inline[:0]
	if id != "" {
		attrs = append(attrs, slog.String(traceIDKey, id))
	}
	if len(h.groups) == 0 {
		for a := range r.Attrs {
			attrs = append(attrs, a)
		}
	} else {
		attrs = append(attrs, h.nest(r))
	}
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	out.AddAttrs(attrs...)
	return h.next.Handle(ctx, out)
}

// nest returns the open groups as one attribute: the outermost group, which
// holds its own attributes and the next group, and so on down to the innermost
// one, which also holds the attributes of r. A group without any attribute is
// empty, and slog leaves empty groups out.
func (h *traceHandler) nest(r slog.Record) slog.Attr {
	last := len(h.groups) - 1
	innermost := h.groups[last]
	members := make([]slog.Attr, 0, len(innermost.attrs)+r.NumAttrs())
	members = append(members, innermost.attrs...)
	for a := range r.Attrs {
		members = append(members, a)
	}
	group := slog.GroupAttrs(innermost.name, members...)
	for _, g := range slices.Backward(h.groups[:last]) {
		members = make([]slog.Attr, 0, len(g.attrs)+1)
		members = append(append(members, g.attrs...), group)
		group = slog.GroupAttrs(g.name, members...)
	}
	return group
}

func (h *traceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	if len(h.groups) == 0 {
		return &traceHandler{next: h.next.WithAttrs(attrs)}
	}
	groups := slices.Clone(h.groups)
	innermost := &groups[len(groups)-1]
	innermost.attrs = slices.Concat(innermost.attrs, attrs)
	return &traceHandler{next: h.next, groups: groups}
}

func (h *traceHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	groups := make([]openGroup, len(h.groups)+1)
	copy(groups, h.groups)
	groups[len(h.groups)] = openGroup{name: name}
	return &traceHandler{next: h.next, groups: groups}
}
