package queue

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"marigold/internal/store"
)

// RelayInterval is the pause of Relay.Run between two calls of Drain.
const RelayInterval = time.Second

// Publish inserts an event for topic into the outbox through q, so that it
// commits or rolls back with the caller's transaction. payload is encoded as
// Enqueue encodes it. An empty or over-long topic and a payload that cannot be
// encoded are ErrInvalidArgument.
func Publish(ctx context.Context, q store.DBTX, topic string, payload any) error {
	panic("harness:stub phase-02")
}

// Publisher delivers outbox events to whoever listens: the SSE hub in later
// phases. Publish is called with the topic and the JSON payload of one event. An
// error means the event was not delivered and will be offered again.
type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte) error
}

// Relay moves committed outbox events to a Publisher, at least once and in id
// order. It is safe for concurrent use. Obtain one from NewRelay.
type Relay struct{}

// NewRelay returns a relay from the outbox of db to pub that logs to log. A nil
// log discards. It performs no I/O.
func NewRelay(db *sql.DB, pub Publisher, log *slog.Logger) *Relay {
	panic("harness:stub phase-02")
}

// Drain publishes the unpublished outbox rows in ascending id order and marks
// each one published after its publish succeeded. It stops at the first publish
// that fails and returns that error; the row and those after it stay unpublished.
// It returns the number of rows it published.
func (r *Relay) Drain(ctx context.Context) (int, error) {
	panic("harness:stub phase-02")
}

// Run calls Drain at once and then every RelayInterval until ctx ends, and then
// returns nil. A Drain that fails is logged and tried again at the next interval.
func (r *Relay) Run(ctx context.Context) error {
	panic("harness:stub phase-02")
}
