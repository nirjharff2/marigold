package httpx

import "net/http"

// Authed returns h behind the session check. The token is the session cookie or
// the bearer token of the request. Without a valid session it answers 401 as a
// problem with the code unauthenticated and does not call h; when the
// authenticator fails for another reason it answers 500. With a valid session it
// calls h with a request whose context carries the session (auth.SessionFrom).
func (s *Server) Authed(h http.Handler) http.Handler {
	panic("harness:stub phase-03")
}
