package obs

import (
	"expvar"
	"net/http"
	"sync"
)

// publishMu makes "look the name up, publish it when it is free" one step for
// NewCounter and NewGauge. The registry of expvar belongs to the process and
// panics on a name that is published twice.
var publishMu sync.Mutex

// NewCounter returns the *expvar.Int published under name, publishing a new one
// when the name is free. It never panics: when the name is published with another
// type it returns a new variable that is not published. It is safe for concurrent
// use.
func NewCounter(name string) *expvar.Int {
	publishMu.Lock()
	defer publishMu.Unlock()
	switch v := expvar.Get(name).(type) {
	case nil:
		return expvar.NewInt(name)
	case *expvar.Int:
		return v
	default:
		return new(expvar.Int)
	}
}

// NewGauge returns the *expvar.Float published under name, publishing a new one
// when the name is free. It never panics: when the name is published with another
// type it returns a new variable that is not published. It is safe for concurrent
// use.
func NewGauge(name string) *expvar.Float {
	publishMu.Lock()
	defer publishMu.Unlock()
	switch v := expvar.Get(name).(type) {
	case nil:
		return expvar.NewFloat(name)
	case *expvar.Float:
		return v
	default:
		return new(expvar.Float)
	}
}

// MetricsHandler returns the handler that serves every published expvar variable
// as one JSON object, with the content type application/json; charset=utf-8.
func MetricsHandler() http.Handler {
	return expvar.Handler()
}
