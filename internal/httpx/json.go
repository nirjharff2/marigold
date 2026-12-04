package httpx

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
)

// defaultMaxBodyBytes is the cap of a request body when none is configured: 1 MiB.
const defaultMaxBodyBytes = 1 << 20

// jsonContentType is the content type of WriteJSON.
const jsonContentType = "application/json; charset=utf-8"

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
	if status == http.StatusNoContent || status == http.StatusNotModified {
		w.WriteHeader(status)
		return
	}
	// The value is encoded in full first: a failure leaves nothing half-written.
	body, err := json.Marshal(v)
	if err != nil {
		// The encoder's error may quote the value, so it is not sent.
		writeProblem(w, "", Problem{Status: http.StatusInternalServerError, Code: "internal", Detail: "the response could not be encoded"})
		return
	}
	w.Header().Set("Content-Type", jsonContentType)
	w.WriteHeader(status)
	// A write fails when the client has gone: nobody is left to tell.
	_, _ = w.Write(body)
}

// ReadJSON decodes the body of r, at most maxBytes long (1 MiB when maxBytes is
// not positive), as exactly one JSON value into a T, rejecting unknown and
// duplicate members and trailing data. On failure it has written the problem
// response itself (400 invalid_json or 413 body_too_large) and returns the zero
// T and an error wrapping ErrInvalidJSON or ErrBodyTooLarge: the caller returns
// without writing.
func ReadJSON[T any](w http.ResponseWriter, r *http.Request, maxBytes int64) (T, error) {
	var zero T
	if maxBytes <= 0 {
		maxBytes = defaultMaxBodyBytes
	}
	// The whole body is read before it is decoded, so that a body over the
	// cap is too large whatever its first bytes hold.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			Error(w, r, http.StatusRequestEntityTooLarge, "body_too_large", "the request body is larger than this route accepts")
			return zero, ErrBodyTooLarge
		}
		Error(w, r, http.StatusBadRequest, "invalid_json", "the request body could not be read")
		return zero, ErrInvalidJSON
	}
	var v T
	if err := json.Unmarshal(body, &v, json.RejectUnknownMembers(true)); err != nil {
		// The decoder's error may quote the body, so it is neither sent nor returned.
		Error(w, r, http.StatusBadRequest, "invalid_json", "the request body must be exactly one JSON value of the expected form")
		return zero, ErrInvalidJSON
	}
	return v, nil
}
