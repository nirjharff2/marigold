package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// readyTimeout is how long one readiness check may take.
const readyTimeout = 2 * time.Second

// statusBody is the body of the operations routes and of an accepted code request.
type statusBody struct {
	Status string `json:"status"`
}

// healthz answers 200 while the process serves. It does not ask ready.
func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, statusBody{Status: "ok"})
}

// readyz asks ready once, with the context of the request and a timeout: a
// check that honours its context has returned when the timeout has passed. The
// error is logged and never sent.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := s.ready(ctx); err != nil {
			s.log.LogAttrs(r.Context(), slog.LevelWarn, "readiness check failed", slog.Any("error", err))
			Error(w, r, http.StatusServiceUnavailable, "not_ready", "the server is not ready to serve")
			return
		}
	}
	WriteJSON(w, http.StatusOK, statusBody{Status: "ready"})
}
