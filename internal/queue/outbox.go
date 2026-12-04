package queue

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"marigold/internal/store"
)

// RelayInterval is the pause of Relay.Run between two calls of Drain.
const RelayInterval = time.Second

// drainBatch is how many outbox rows one transaction of Drain publishes at most.
const drainBatch = 100

// The statements of the outbox.
const (
	insertEvent = `INSERT INTO outbox (topic, payload) VALUES ($1, $2::jsonb)`
	// The lock conflicts with itself and with nothing a writer or a reader
	// takes: one relay drains the outbox of a schema at a time, and Publish
	// is never held up. It is released when the transaction ends.
	lockOutbox        = `LOCK TABLE outbox IN SHARE UPDATE EXCLUSIVE MODE`
	selectUnpublished = `SELECT id, topic, payload FROM outbox WHERE published_at IS NULL ORDER BY id LIMIT $1`
	markPublished     = `UPDATE outbox SET published_at = now() WHERE id = $1`
)

// Publish inserts an event for topic into the outbox through q, so that it
// commits or rolls back with the caller's transaction. payload is encoded as
// Enqueue encodes it. An empty or over-long topic and a payload that cannot be
// encoded are ErrInvalidArgument.
func Publish(ctx context.Context, q store.DBTX, topic string, payload any) error {
	if !validName(topic) {
		return fmt.Errorf("%w: the topic must hold 1 to 64 bytes", ErrInvalidArgument)
	}
	encoded, err := encodePayload(payload)
	if err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, insertEvent, topic, encoded); err != nil {
		return fmt.Errorf("insert an outbox event: %w", err)
	}
	return nil
}

// Publisher delivers outbox events to whoever listens: the SSE hub in later
// phases. Publish is called with the topic and the JSON payload of one event. An
// error means the event was not delivered and will be offered again.
type Publisher interface {
	Publish(ctx context.Context, topic string, payload []byte) error
}

// Relay moves committed outbox events to a Publisher, at least once and in id
// order. It is safe for concurrent use. Obtain one from NewRelay.
type Relay struct {
	db  *sql.DB
	pub Publisher
	log *slog.Logger
}

// NewRelay returns a relay from the outbox of db to pub that logs to log. A nil
// log discards. It performs no I/O.
func NewRelay(db *sql.DB, pub Publisher, log *slog.Logger) *Relay {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Relay{db: db, pub: pub, log: log}
}

// Drain publishes the unpublished outbox rows in ascending id order and marks
// each one published after its publish succeeded. It stops at the first publish
// that fails and returns that error; the row and those after it stay unpublished.
// It returns the number of rows it published.
func (r *Relay) Drain(ctx context.Context) (int, error) {
	published := 0
	for {
		n, more, err := r.drainBatch(ctx)
		published += n
		if err != nil {
			return published, fmt.Errorf("drain the outbox: %w", withContextErr(ctx, err))
		}
		if !more {
			return published, nil
		}
	}
}

// outboxEvent is one unpublished row of the outbox.
type outboxEvent struct {
	id      int64
	topic   string
	payload []byte
}

// drainBatch publishes up to drainBatch rows in one transaction that holds the
// lock of the outbox, and commits their marks: also those of the rows before a
// publish that failed, whose error it returns. more reports that the batch was
// full, so that rows may be left.
func (r *Relay) drainBatch(ctx context.Context) (published int, more bool, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	committed := false
	defer func() {
		if !committed {
			// The error of the batch is what the caller learns; the marks
			// of a transaction that is lost are published again.
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, lockOutbox); err != nil {
		return 0, false, err
	}
	events, err := selectEvents(ctx, tx)
	if err != nil {
		return 0, false, err
	}
	var pubErr error
	for _, ev := range events {
		if pubErr = r.pub.Publish(ctx, ev.topic, ev.payload); pubErr != nil {
			break
		}
		if _, err := tx.ExecContext(ctx, markPublished, ev.id); err != nil {
			return published, false, err
		}
		published++
	}
	committed = true
	if err := tx.Commit(); err != nil {
		return published, false, err
	}
	return published, pubErr == nil && len(events) == drainBatch, pubErr
}

// selectEvents reads the oldest unpublished rows, at most drainBatch of them.
func selectEvents(ctx context.Context, tx *sql.Tx) ([]outboxEvent, error) {
	rows, err := tx.QueryContext(ctx, selectUnpublished, drainBatch)
	if err != nil {
		return nil, err
	}
	// Close reports nothing that rows.Err does not.
	defer func() { _ = rows.Close() }()
	var events []outboxEvent
	for rows.Next() {
		var ev outboxEvent
		if err := rows.Scan(&ev.id, &ev.topic, &ev.payload); err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

// Run calls Drain at once and then every RelayInterval until ctx ends, and then
// returns nil. A Drain that fails is logged and tried again at the next interval.
func (r *Relay) Run(ctx context.Context) error {
	pause := time.NewTimer(0)
	defer pause.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pause.C:
		}
		if _, err := r.Drain(ctx); err != nil && ctx.Err() == nil {
			r.log.WarnContext(ctx, "draining the outbox failed", "error", err.Error())
		}
		pause.Reset(RelayInterval)
	}
}
