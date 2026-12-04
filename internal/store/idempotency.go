package store

import (
	"context"
	"errors"
	"time"
)

// ErrInFlight is the error of Idempotency.Begin for a key that another caller
// began and has not finished.
var ErrInFlight = errors.New("store: request with this idempotency key is in flight")

// ErrInvalidArgument is the error of Idempotency and Audit for an argument the
// contract rejects: an empty or over-long scope or key, a ttl that is not
// positive, an empty actor or action.
var ErrInvalidArgument = errors.New("store: invalid argument")

// ErrInvalidJSON is the error of Idempotency.Finish for a response that is not
// one valid JSON value, and of Audit.Append for a detail that cannot be encoded.
var ErrInvalidJSON = errors.New("store: invalid JSON")

// Idempotency is the repository of the idempotency_keys table. It has no state:
// use store.Idempotency{}.
type Idempotency struct{}

// Begin claims key in scope for ttl. The first caller gets replay == false and
// goes on to do the work. A later caller gets replay == true and the response
// that Finish stored, or ErrInFlight while no response is stored. A key whose
// expires_at has passed counts as absent and is claimed anew. An empty scope or
// key, one longer than 255 bytes and a ttl that is not positive are
// ErrInvalidArgument.
func (Idempotency) Begin(ctx context.Context, q DBTX, scope, key string, ttl time.Duration) (response []byte, replay bool, err error) {
	panic("harness:stub phase-02")
}

// Finish stores response, one JSON value, as the response of key in scope. It is
// ErrNotFound when the key was not begun and ErrInvalidJSON when response is not
// valid JSON.
func (Idempotency) Finish(ctx context.Context, q DBTX, scope, key string, response []byte) error {
	panic("harness:stub phase-02")
}

// Purge deletes every key whose expires_at is not after now and returns how many
// it deleted.
func (Idempotency) Purge(ctx context.Context, q DBTX, now time.Time) (int, error) {
	panic("harness:stub phase-02")
}
