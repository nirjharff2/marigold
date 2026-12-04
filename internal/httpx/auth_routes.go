package httpx

import "marigold/internal/auth"

// RegisterAuth registers the sign-in routes on s, served by svc:
// POST /v1/auth/code {contact} answers 202, the same for a known and an unknown
// contact; POST /v1/auth/verify {contact, code} answers 200 and sets the session
// cookie; POST /v1/auth/logout answers 204, clears the cookie and revokes the
// session. Errors are problems with the codes of the phase-03 contract.
func RegisterAuth(s *Server, svc *auth.Service) {
	panic("harness:stub phase-03")
}
