package httpx

import (
	"errors"
	"net/http"
)

// ErrInvalidJSON is the error of ReadJSON for a body that is not exactly one
// JSON value that decodes into T: malformed JSON, an unknown or a duplicate
// member, a wrong type, trailing data, an empty body.
var ErrInvalidJSON = errors.New("httpx: invalid JSON body")

// ErrBodyTooLarge is the error of ReadJSON for a body longer than the cap.
var ErrBodyTooLarge = errors.New("httpx: body too large")

// WriteJSON writes v as JSON with the given status and the content type
// application/json; charset=utf-8. For 204 and 304 it writes the status only. A
// value that cannot be encoded is answered with 500 and a problem document with
// the code internal.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	panic("harness:stub phase-03")
}

// ReadJSON decodes the body of r, at most maxBytes long (1 MiB when maxBytes is
// not positive), as exactly one JSON value into a T, rejecting unknown and
// duplicate members and trailing data. On failure it has written the problem
// response itself (400 invalid_json or 413 body_too_large) and returns the zero
// T and an error wrapping ErrInvalidJSON or ErrBodyTooLarge: the caller returns
// without writing.
func ReadJSON[T any](w http.ResponseWriter, r *http.Request, maxBytes int64) (T, error) {
	panic("harness:stub phase-03")
}
