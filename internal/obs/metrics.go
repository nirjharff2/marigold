package obs

import (
	"expvar"
	"net/http"
)

// NewCounter returns the *expvar.Int published under name, publishing a new one
// when the name is free. It never panics: when the name is published with another
// type it returns a new variable that is not published. It is safe for concurrent
// use.
func NewCounter(name string) *expvar.Int {
	panic("harness:stub phase-00")
}

// NewGauge returns the *expvar.Float published under name, publishing a new one
// when the name is free. It never panics: when the name is published with another
// type it returns a new variable that is not published. It is safe for concurrent
// use.
func NewGauge(name string) *expvar.Float {
	panic("harness:stub phase-00")
}

// MetricsHandler returns the handler that serves every published expvar variable
// as one JSON object, with the content type application/json; charset=utf-8.
func MetricsHandler() http.Handler {
	panic("harness:stub phase-00")
}
