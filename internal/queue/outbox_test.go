package queue_test

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// drain calls Drain and returns its two results.
func drain(t *testing.T, r *queue.Relay) (int, error) {
	t.Helper()
	return r.Drain(t.Context())
}

// checkDrain asserts that Drain published n rows without an error.
func checkDrain(t *testing.T, r *queue.Relay, what string, want int) {
	t.Helper()
	if n, err := drain(t, r); err != nil || n != want {
		t.Fatalf("%s: Drain returned %d, %v, want %d, nil", what, n, err, want)
	}
}

// AC-02-9: an outbox row published in a transaction that rolls back does not
// exist and is never delivered.
func TestDrainNeverDeliversARowOfARolledBackTransaction(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	pub := &recorder{}
	relay := queue.NewRelay(db, pub, nil)

	checkDrain(t, relay, "an empty outbox", 0)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }() // a second rollback only reports sql.ErrTxDone
	if err := queue.Publish(ctx, tx, "topic.lost", map[string]any{"n": 1}); err != nil {
		t.Fatalf("Publish on the transaction returned the error %v, want nil", err)
	}
	if n := countRows(t, tx, "SELECT count(*) FROM outbox WHERE topic = 'topic.lost' AND published_at IS NULL"); n != 1 {
		t.Errorf("the publishing transaction sees %d unpublished rows of its own, want 1", n)
	}
	// The transaction is still open: its row is not committed.
	checkDrain(t, relay, "while the publishing transaction is open", 0)
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}

	checkDrain(t, relay, "after the rollback", 0)
	if calls := pub.topics(); len(calls) != 0 {
		t.Errorf("the publisher was called for %q, want no call: the row was rolled back", calls)
	}
	if n := countRows(t, db, "SELECT count(*) FROM outbox"); n != 0 {
		t.Errorf("outbox holds %d rows after the rollback, want 0", n)
	}
}

// AC-02-9: Drain delivers the committed rows in ascending order of id, with
// the topic and the JSON payload of each, marks each one published and never
// passes a published row to the publisher again.
func TestDrainDeliversCommittedRowsInOrderAndMarksThem(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	pub := &recorder{}
	relay := queue.NewRelay(db, pub, nil)

	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		return queue.Publish(ctx, tx, "topic.a", map[string]any{"n": 1})
	})
	if err != nil {
		t.Fatalf("Publish in a committed transaction: %v", err)
	}
	publish(t, db, "topic.b", jsontext.Value(`{"n":2}`))
	publish(t, db, "topic.c", struct {
		N int `json:"n"`
	}{3})

	for i, row := range outboxRows(t, db) {
		if row.Published {
			t.Errorf("row %d (%s) has a published_at before any Drain, want NULL", i+1, row.Topic)
		}
	}

	checkDrain(t, relay, "three committed rows", 3)
	calls := pub.calls()
	if got, want := pub.topics(), []string{"topic.a", "topic.b", "topic.c"}; !slices.Equal(got, want) {
		t.Fatalf("the publisher was called for %q, want %q in that order", got, want)
	}
	for i, call := range calls {
		checkJSON(t, "the payload of "+call.topic, call.payload, fmt.Sprintf(`{"n":%d}`, i+1))
	}
	rows := outboxRows(t, db)
	if len(rows) != 3 {
		t.Fatalf("outbox holds %d rows, want 3", len(rows))
	}
	for _, row := range rows {
		if !row.Published {
			t.Errorf("the row of %s has no published_at after its publish succeeded", row.Topic)
		}
	}
	if n := countRows(t, db, "SELECT count(*) FROM outbox WHERE published_at > now() + interval '1 minute' OR published_at < created_at - interval '1 minute'"); n != 0 {
		t.Errorf("%d rows have a published_at that is not the database's now()", n)
	}

	checkDrain(t, relay, "a second Drain", 0)
	if got := len(pub.calls()); got != 3 {
		t.Errorf("the publisher was called %d times after the second Drain, want 3: a published row is never passed again", got)
	}

	// A row committed later is the only one of the next Drain.
	publish(t, db, "topic.d", nil)
	checkDrain(t, relay, "one more row", 1)
	calls = pub.calls()
	if len(calls) != 4 || calls[3].topic != "topic.d" {
		t.Fatalf("the publisher was called for %q, want topic.d as its fourth call", pub.topics())
	}
	checkJSON(t, "the payload of topic.d", calls[3].payload, `null`)
}

// AC-02-9: when a publish fails, Drain stops and returns the number of rows it
// published and that error; the failed row and every later row stay
// unpublished, and a later Drain delivers them, starting with the failed row.
func TestDrainStopsAtAFailingPublishAndDeliversTheRowLater(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	pub := &recorder{}
	pub.failFor("topic.b", errBoom, -1)
	relay := queue.NewRelay(db, pub, nil)

	publish(t, db, "topic.a", map[string]any{"n": 1})
	publish(t, db, "topic.b", map[string]any{"n": 2})
	publish(t, db, "topic.c", map[string]any{"n": 3})

	n, err := drain(t, relay)
	if n != 1 || !errors.Is(err, errBoom) {
		t.Fatalf("Drain returned %d, %v, want 1 and an error that is the error of the publisher", n, err)
	}
	if got, want := pub.topics(), []string{"topic.a", "topic.b"}; !slices.Equal(got, want) {
		t.Errorf("the publisher was called for %q, want %q: no call after the one that failed", got, want)
	}
	wantPublished := map[string]bool{"topic.a": true, "topic.b": false, "topic.c": false}
	for _, row := range outboxRows(t, db) {
		if row.Published != wantPublished[row.Topic] {
			t.Errorf("after the failed Drain the row of %s is published: %v, want %v", row.Topic, row.Published, wantPublished[row.Topic])
		}
	}

	// While the publisher fails, every Drain starts with the failed row again.
	n, err = drain(t, relay)
	if n != 0 || !errors.Is(err, errBoom) {
		t.Errorf("a Drain that fails at its first row returned %d, %v, want 0 and the error of the publisher", n, err)
	}
	if got, want := pub.topics(), []string{"topic.a", "topic.b", "topic.b"}; !slices.Equal(got, want) {
		t.Errorf("the publisher was called for %q, want %q", got, want)
	}

	pub.failFor("", nil, 0)
	checkDrain(t, relay, "after the failure was cleared", 2)
	calls := pub.calls()
	if got, want := pub.topics(), []string{"topic.a", "topic.b", "topic.b", "topic.b", "topic.c"}; !slices.Equal(got, want) {
		t.Fatalf("the publisher was called for %q, want %q: the failed row first, then the one after it", got, want)
	}
	checkJSON(t, "the payload of topic.b", calls[3].payload, `{"n":2}`)
	checkJSON(t, "the payload of topic.c", calls[4].payload, `{"n":3}`)
	for _, row := range outboxRows(t, db) {
		if !row.Published {
			t.Errorf("the row of %s is still unpublished", row.Topic)
		}
	}
	checkDrain(t, relay, "with nothing left", 0)
}

// AC-02-9: when its context has ended, Drain returns the error of the context,
// publishes nothing and marks nothing.
func TestDrainReturnsTheErrorOfAnEndedContext(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	pub := &recorder{}
	relay := queue.NewRelay(db, pub, nil)
	publish(t, db, "topic.a", map[string]any{"n": 1})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	n, err := relay.Drain(ctx)
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("Drain with a cancelled context returned %d, %v, want 0 and an error that is context.Canceled", n, err)
	}
	if rows := outboxRows(t, db); len(rows) != 1 || rows[0].Published {
		t.Errorf("after the Drain with a cancelled context the outbox holds %+v, want its one row unpublished", rows)
	}
	checkDrain(t, relay, "with a live context", 1)
}

// AC-02-18: Publish rejects an empty topic, a topic of more than 64 bytes and
// a payload that cannot be encoded with ErrInvalidArgument and inserts
// nothing; a topic of exactly 64 bytes is accepted.
func TestPublishRejectsInvalidArguments(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	tests := []struct {
		name    string
		topic   string
		payload any
	}{
		{"an empty topic", "", map[string]any{"n": 1}},
		{"a topic of 65 bytes", strings.Repeat("t", 65), map[string]any{"n": 1}},
		{"a channel as payload", "topic.bad", make(chan int)},
		{"a jsontext.Value that is not JSON", "topic.bad", jsontext.Value("{")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := queue.Publish(t.Context(), db, tc.topic, tc.payload)
			if !errors.Is(err, queue.ErrInvalidArgument) {
				t.Errorf("Publish returned the error %v, want one that is queue.ErrInvalidArgument", err)
			}
			if n := countRows(t, db, "SELECT count(*) FROM outbox"); n != 0 {
				t.Errorf("outbox holds %d rows after the rejected call, want 0", n)
			}
		})
	}

	longest := strings.Repeat("t", 64)
	publish(t, db, longest, map[string]any{"n": 1})
	rows := outboxRows(t, db)
	if len(rows) != 1 || rows[0].Topic != longest || rows[0].Published {
		t.Fatalf("after a Publish with a topic of 64 bytes the outbox holds %+v, want that one row, unpublished", rows)
	}
	checkJSON(t, "the stored payload", []byte(rows[0].Payload), `{"n":1}`)
	if n := countRows(t, db, "SELECT count(*) FROM outbox WHERE created_at IS NOT NULL AND published_at IS NULL"); n != 1 {
		t.Errorf("%d rows have a created_at and no published_at, want 1", n)
	}
}

// AC-02-18: concurrent Drain calls, from two relays on one schema, do not
// overlap: every row is passed to the publisher exactly once in total, and the
// calls, taken together in the order they were made, are in ascending order of
// id.
func TestDrainConcurrentCallsDeliverEveryRowOnceInOrder(t *testing.T) {
	t.Parallel()
	const rows, callers = 300, 4
	db := storetest.DB(t)
	ctx := bounded(t)
	pub := &recorder{}
	relays := []*queue.Relay{queue.NewRelay(db, pub, nil), queue.NewRelay(db, pub, nil)}

	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		for i := range rows {
			if err := queue.Publish(ctx, tx, "topic.many", map[string]any{"n": i}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("publish %d rows: %v", rows, err)
	}
	if n := countRows(t, db, "SELECT count(*) FROM outbox"); n != rows {
		t.Fatalf("outbox holds %d rows, want %d", n, rows)
	}

	counts := make([]int, callers)
	errs := make([]error, callers)
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			<-barrier
			counts[i], errs[i] = relays[i%len(relays)].Drain(ctx)
		})
	}
	close(barrier)
	wg.Wait()

	total := 0
	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("Drain of caller %d returned the error %v, want nil", i, errs[i])
		}
		total += counts[i]
	}
	if total != rows {
		t.Errorf("the four Drain calls published %v rows, %d in total, want %d", counts, total, rows)
	}

	calls := pub.calls()
	if len(calls) != rows {
		t.Fatalf("the publisher was called %d times, want %d: every row exactly once", len(calls), rows)
	}
	seen := make([]bool, rows)
	previous := -1
	for i, call := range calls {
		var payload struct {
			N int `json:"n"`
		}
		if err := json.Unmarshal(call.payload, &payload); err != nil {
			t.Fatalf("call %d has the payload %q, which does not decode: %v", i, call.payload, err)
		}
		if payload.N < 0 || payload.N >= rows {
			t.Fatalf("call %d has n = %d, which no row holds", i, payload.N)
		}
		if seen[payload.N] {
			t.Errorf("the row with n = %d was passed to the publisher twice", payload.N)
		}
		seen[payload.N] = true
		if payload.N <= previous {
			t.Errorf("call %d has n = %d after n = %d, want the calls in ascending order of id", i, payload.N, previous)
		}
		previous = payload.N
	}
	if n := countRows(t, db, "SELECT count(*) FROM outbox WHERE published_at IS NULL"); n != 0 {
		t.Errorf("%d rows are unpublished after the Drain calls, want 0", n)
	}
}

// AC-02-18: Relay.Run delivers a committed row without a call to Drain,
// survives a failing publisher and offers the row again one RelayInterval
// later, and returns nil when its context is cancelled.
func TestRelayRunDeliversRowsAndSurvivesAFailingPublisher(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	bound := bounded(t)
	if queue.RelayInterval != time.Second {
		t.Fatalf("queue.RelayInterval = %v, want 1s", queue.RelayInterval)
	}
	pub := &recorder{seen: make(chan event, 64)}
	pub.failFor("topic.flaky", errBoom, 1)
	relay := queue.NewRelay(db, pub, nil)

	run := start(t, bound, relay.Run)
	publish(t, db, "topic.flaky", map[string]any{"n": 1})

	first := receive(bound, t, pub.seen, "the first call of the publisher")
	if first.topic != "topic.flaky" {
		t.Fatalf("the publisher was called for %q, want topic.flaky", first.topic)
	}
	if run.returned() {
		t.Fatalf("Run returned %v after a publish failed, want it to keep running", run.join())
	}
	second := receive(bound, t, pub.seen, "the second call of the publisher, one RelayInterval later")
	if second.topic != "topic.flaky" {
		t.Fatalf("the publisher was called for %q, want topic.flaky again", second.topic)
	}
	checkJSON(t, "the payload of the second call", second.payload, `{"n":1}`)
	if gap := second.at.Sub(first.at); gap < queue.RelayInterval-100*time.Millisecond {
		t.Errorf("the failed row was offered again after %v, want it one RelayInterval, %v, after the failed Drain", gap, queue.RelayInterval)
	}
	waitFor(bound, t, "the marking of the row", func() bool {
		rows := outboxRows(t, db)
		return len(rows) == 1 && rows[0].Published
	})

	// A row committed while Run is running is delivered too.
	publish(t, db, "topic.next", map[string]any{"n": 2})
	if third := receive(bound, t, pub.seen, "the call of the publisher for the next row"); third.topic != "topic.next" {
		t.Errorf("the publisher was called for %q, want topic.next", third.topic)
	}
	waitFor(bound, t, "the marking of the next row", func() bool {
		return countRows(t, db, "SELECT count(*) FROM outbox WHERE published_at IS NULL") == 0
	})

	run.stop(t)
	if got, want := pub.topics(), []string{"topic.flaky", "topic.flaky", "topic.next"}; !slices.Equal(got, want) {
		t.Errorf("the publisher was called for %q, want %q", got, want)
	}
}

// AC-02-18: a Relay.Run whose context has ended before the call returns nil.
func TestRelayRunReturnsNilForAnEndedContext(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	bound := bounded(t)
	relay := queue.NewRelay(db, &recorder{}, nil)

	ctx, cancel := context.WithCancel(bound)
	cancel()
	done := make(chan error, 1)
	go func() { done <- relay.Run(ctx) }()
	if err := receive(bound, t, done, "the return of Run"); err != nil {
		t.Errorf("Run with a cancelled context returned the error %v, want nil", err)
	}
}

// AC-02-18: Relay.Run on a pool that is closed keeps running, logs the failed
// Drain at level WARN and returns nil when its context is cancelled.
func TestRelayRunSurvivesAFailingDatabase(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	bound := bounded(t)
	closed := openOn(t, db, store.Options{}, false)
	if err := closed.Close(); err != nil {
		t.Fatalf("close the second pool: %v", err)
	}
	log, buf := jsonLogger()
	pub := &recorder{}
	relay := queue.NewRelay(closed, pub, log)

	run := start(t, bound, relay.Run)
	waitFor(bound, t, "a log record at level WARN", func() bool {
		return strings.Contains(buf.String(), `"level":"WARN"`)
	})
	if run.returned() {
		t.Fatalf("Run returned %v on a closed pool, want it to keep running until its context is cancelled", run.join())
	}
	run.stop(t)
	if calls := pub.topics(); len(calls) != 0 {
		t.Errorf("the publisher was called for %q on a closed pool, want no call", calls)
	}
}
