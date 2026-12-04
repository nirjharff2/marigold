// Package otp is the door to the outside world for one-time codes: the Sender
// interface that an SMS or email provider implements, and a fake that records.
package otp

import (
	"context"
	"sync"
)

// Sender delivers a one-time code to a contact: an SMS or an email in
// production. contact is a normalised contact (auth.NormalizeContact). An error
// means the code was not delivered. An implementation is safe for concurrent use
// and never logs the code.
type Sender interface {
	Send(ctx context.Context, contact, code string) error
}

// Recorder is a Sender that delivers to nobody and remembers the last code of
// every contact: the fake for tests and for a process without a real sender. It
// is safe for concurrent use. Obtain one from NewRecorder.
type Recorder struct {
	mu   sync.Mutex
	last map[string]string // guarded by mu: the last code of every contact
}

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder {
	return &Recorder{last: make(map[string]string)}
}

// Send records code as the last code of contact and returns nil. It does not
// look at ctx.
func (r *Recorder) Send(ctx context.Context, contact, code string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last[contact] = code
	return nil
}

// Last returns the code of the most recent Send for contact, compared byte for
// byte, and true; or "" and false when there was none.
func (r *Recorder) Last(contact string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	code, ok := r.last[contact]
	return code, ok
}
