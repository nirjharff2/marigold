package obs

import (
	"net/http"
	"net/http/pprof"
)

// RegisterPprof mounts the pprof handlers under /debug/pprof/ on mux: the index,
// cmdline, profile, symbol, trace and every named profile, goroutineleak included.
// It registers the five GET patterns of the phase-00 contract on mux and nothing
// anywhere else, in particular nothing on http.DefaultServeMux.
func RegisterPprof(mux *http.ServeMux) {
	// The index handler also serves every profile of runtime/pprof by name.
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
}
