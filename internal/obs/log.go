// Package obs is the observability core of Marigold: a structured logger that
// redacts secrets and personal data, trace ids and spans behind a SpanSink,
// expvar metrics and the pprof routes. It imports nothing else under internal/.
package obs

import (
	"io"
	"log/slog"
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
	panic("harness:stub phase-00")
}

// FactRef returns slog.String("fact", "fact:"+key): the way to log which fact was
// touched. It carries a key, never a value.
func FactRef(key string) slog.Attr {
	panic("harness:stub phase-00")
}
