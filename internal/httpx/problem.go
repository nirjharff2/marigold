package httpx

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"

	"marigold/internal/obs"
)

// problemContentType is the content type of every error response.
const problemContentType = "application/problem+json"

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
	traceID := ""
	if r != nil {
		traceID = obs.TraceID(r.Context())
	}
	writeProblem(w, traceID, p)
}

// Error is WriteProblem(w, r, Problem{Status: status, Code: code, Detail: detail}).
func Error(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	WriteProblem(w, r, Problem{Status: status, Code: code, Detail: detail})
}

// writeProblem writes p with its defaults for a request whose trace id is
// traceID, or for none when that is empty.
func writeProblem(w http.ResponseWriter, traceID string, p Problem) {
	if p.Status < 100 || p.Status > 599 {
		p.Status = http.StatusInternalServerError
	}
	if p.Type == "" {
		p.Type = "about:blank"
	}
	if p.Title == "" {
		p.Title = http.StatusText(p.Status)
	}
	if p.Instance == "" && traceID != "" {
		p.Instance = "urn:marigold:trace:" + traceID
	}
	// A Problem is strings and a number: with invalid UTF-8 allowed nothing
	// in it can refuse to be encoded.
	body, err := json.Marshal(p, jsontext.AllowInvalidUTF8(true))
	if err != nil {
		body = []byte(`{"type":"about:blank","title":"Internal Server Error","status":500,"code":"internal"}`)
		p.Status = http.StatusInternalServerError
	}
	h := w.Header()
	h.Set("Content-Type", problemContentType)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(p.Status)
	// A write fails when the client has gone: nobody is left to tell.
	_, _ = w.Write(body)
}
