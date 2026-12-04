package httpx

import "net/http"

// Problem is an RFC 9457 problem document, the body of every error response.
// Code is the stable, machine-readable reason, such as "not_found".
type Problem struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitzero"`
	Instance string `json:"instance,omitzero"`
	Code     string `json:"code,omitzero"`
}

// WriteProblem writes p as application/problem+json with the status p.Status,
// Cache-Control: no-store and X-Content-Type-Options: nosniff. It fills an empty
// Type with "about:blank", an empty Title with the status text, a Status outside
// 100 to 599 with 500, and an empty Instance with "urn:marigold:trace:" + the
// trace id of r, when the context of r carries one.
func WriteProblem(w http.ResponseWriter, r *http.Request, p Problem) {
	panic("harness:stub phase-03")
}

// Error is WriteProblem(w, r, Problem{Status: status, Code: code, Detail: detail}).
func Error(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	panic("harness:stub phase-03")
}
