package obs

import "net/http"

// RegisterPprof mounts the pprof handlers under /debug/pprof/ on mux: the index,
// cmdline, profile, symbol, trace and every named profile, goroutineleak included.
// It registers the five GET patterns of the phase-00 contract on mux and nothing
// anywhere else, in particular nothing on http.DefaultServeMux.
func RegisterPprof(mux *http.ServeMux) {
	panic("harness:stub phase-00")
}
