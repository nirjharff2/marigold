package queue_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/stdlib"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The tests of Wait run on real time and are not parallel: a notification
// channel belongs to the database and not to a schema, so every Enqueue of
// another test wakes a Wait. Each test tolerates such an early wake-up.

// commitEnqueue commits one job on queueName in a transaction of its own.
func commitEnqueue(ctx context.Context, db *sql.DB, queueName string) error {
	return store.InTx(ctx, db, func(tx *sql.Tx) error {
		_, err := queue.Enqueue(ctx, tx, "test.wait", map[string]any{"n": 1}, queue.EnqueueOptions{Queue: queueName})
		return err
	})
}

// waitResult is what one call of Wait returned, and when.
type waitResult struct {
	err error
	at  time.Time
}

// goWait calls q.Wait in a goroutine.
func goWait(ctx context.Context, q *queue.Queue) <-chan waitResult {
	done := make(chan waitResult, 1)
	go func() {
		err := q.Wait(ctx)
		done <- waitResult{err: err, at: time.Now()}
	}()
	return done
}

// waitWhileEnqueueing calls Wait on q and commits one Enqueue through db every
// 50 ms until Wait returns. It returns the result and the instants after each
// commit.
func waitWhileEnqueueing(ctx context.Context, t *testing.T, q *queue.Queue, db *sql.DB) (waitResult, []time.Time) {
	t.Helper()
	done := goWait(ctx, q)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var commits []time.Time
	for {
		select {
		case res := <-done:
			return res, commits
		case <-tick.C:
			if err := commitEnqueue(ctx, db, "q-wait"); err != nil {
				t.Fatalf("commit an Enqueue while Wait is waiting: %v", err)
			}
			commits = append(commits, time.Now())
		case <-ctx.Done():
			t.Fatalf("Wait did not return within the bound of the test although %d jobs were enqueued and committed", len(commits))
		}
	}
}

// AC-02-6: Wait returns nil within one second of another connection
// committing an Enqueue, long before its poll interval of one minute.
func TestWaitReturnsWhenAnEnqueueCommits(t *testing.T) {
	db := storetest.DB(t)
	ctx := bounded(t)
	q := queue.New(db, queue.Config{PollInterval: time.Minute})

	started := time.Now()
	res, commits := waitWhileEnqueueing(ctx, t, q, db)
	if res.err != nil {
		t.Fatalf("Wait returned the error %v, want nil for a notification", res.err)
	}
	if elapsed := res.at.Sub(started); elapsed >= testBound {
		t.Errorf("Wait returned after %v, want it long before its poll interval of one minute", elapsed)
	}
	// The last commit that preceded the return is the one that woke Wait, or
	// one that followed it at once. A wake-up before the first commit is the
	// notification of another schema.
	var last time.Time
	for _, at := range commits {
		if !at.After(res.at) {
			last = at
		}
	}
	if !last.IsZero() {
		if lag := res.at.Sub(last); lag >= time.Second {
			t.Errorf("Wait returned %v after the last commit that preceded its return, want less than one second", lag)
		}
	}
}

// AC-02-6: Enqueue announces its job with one notification on marigold_jobs
// whose payload is the queue name, delivered when and only when the enqueueing
// transaction commits.
func TestEnqueueNotifiesItsQueueWhenItsTransactionCommits(t *testing.T) {
	db := storetest.DB(t)
	ctx := bounded(t)
	if queue.Channel != "marigold_jobs" {
		t.Fatalf("queue.Channel = %q, want marigold_jobs", queue.Channel)
	}
	suffix := uuid.NewV7().String()
	rolledBack, committed, last := "q-rb-"+suffix, "q-wait-"+suffix, "q-end-"+suffix

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("take a connection: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "LISTEN marigold_jobs"); err != nil {
		t.Fatalf("LISTEN marigold_jobs: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "UNLISTEN marigold_jobs") // the pool is closed with the test anyway
	}()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	if _, err := queue.Enqueue(ctx, tx, "test.notify", nil, queue.EnqueueOptions{Queue: rolledBack}); err != nil {
		t.Fatalf("Enqueue in the transaction that is rolled back: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if err := commitEnqueue(ctx, db, committed); err != nil {
		t.Fatalf("commit an Enqueue on %s: %v", committed, err)
	}
	if err := commitEnqueue(ctx, db, last); err != nil {
		t.Fatalf("commit an Enqueue on %s: %v", last, err)
	}

	// Read notifications up to and including the one of the last job. Those
	// of other schemas arrive on the same channel and are passed over.
	payloads := map[string]int{}
	err = conn.Raw(func(driverConn any) error {
		c, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("the driver connection is a %T, want a *stdlib.Conn", driverConn)
		}
		for {
			n, err := c.Conn().WaitForNotification(ctx)
			if err != nil {
				return fmt.Errorf("wait for a notification: %w", err)
			}
			if n.Channel != queue.Channel {
				return fmt.Errorf("a notification arrived on the channel %q, want only %q", n.Channel, queue.Channel)
			}
			payloads[n.Payload]++
			if n.Payload == last {
				return nil
			}
		}
	})
	if err != nil {
		t.Fatalf("the notification of the committed Enqueue did not arrive: %v", err)
	}
	if got := payloads[committed]; got != 1 {
		t.Errorf("%d notifications with the payload %q arrived, want exactly one: the queue name of the committed job", got, committed)
	}
	if got := payloads[rolledBack]; got != 0 {
		t.Errorf("%d notifications arrived for the job whose transaction was rolled back, want none", got)
	}
}

// AC-02-6: Wait returns nil when its poll interval has elapsed and no
// notification arrived, and not before.
func TestWaitReturnsAfterThePollInterval(t *testing.T) {
	db := storetest.DB(t)
	ctx := bounded(t)
	const interval = 300 * time.Millisecond
	q := queue.New(db, queue.Config{PollInterval: interval})

	var seen []time.Duration
	for range 5 {
		started := time.Now()
		err := q.Wait(ctx)
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("Wait returned the error %v, want nil after its poll interval", err)
		}
		if elapsed >= 10*time.Second {
			t.Fatalf("Wait returned after %v, want it after its poll interval of %v", elapsed, interval)
		}
		if elapsed >= interval {
			return
		}
		// An early return is the notification of another schema.
		seen = append(seen, elapsed)
	}
	t.Errorf("five calls of Wait returned after %v, each before the poll interval of %v: Wait does not wait", seen, interval)
}

// AC-02-6: Wait returns the error of its context when the context is
// cancelled while it waits.
func TestWaitReturnsWhenItsContextIsCancelled(t *testing.T) {
	db := storetest.DB(t)
	bound := bounded(t)
	q := queue.New(db, queue.Config{PollInterval: time.Minute})

	// A wake-up by the notification of another schema returns nil before the
	// cancellation is seen: such a call is made again.
	for range 50 {
		ctx, cancel := context.WithCancel(bound)
		started := time.Now()
		done := goWait(ctx, q)
		// Wait holds one connection of the pool while it waits.
		tick := time.NewTicker(pollEvery)
		var res waitResult
		returned := false
		for !returned && db.Stats().InUse == 0 {
			select {
			case res = <-done:
				returned = true
			case <-tick.C:
			case <-bound.Done():
				tick.Stop()
				cancel()
				t.Fatal("Wait neither took a connection nor returned within the bound of the test")
			}
		}
		tick.Stop()
		cancel()
		if !returned {
			res = receive(bound, t, done, "the return of Wait after its context was cancelled")
		}
		if errors.Is(res.err, context.Canceled) {
			if elapsed := res.at.Sub(started); elapsed >= testBound {
				t.Errorf("Wait returned %v after it was called, want it as soon as its context was cancelled", elapsed)
			}
			return
		}
		if res.err != nil {
			t.Fatalf("Wait returned the error %v, want one that is context.Canceled", res.err)
		}
	}
	t.Error("50 calls of Wait whose context was cancelled all returned nil, want an error that is context.Canceled")
}

// AC-02-6: Wait returns the error of a context that had ended before the call.
func TestWaitReturnsAtOnceForAnEndedContext(t *testing.T) {
	db := storetest.DB(t)
	bound := bounded(t)
	q := queue.New(db, queue.Config{PollInterval: time.Minute})

	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(bound)
		cancel()
		res := receive(bound, t, goWait(ctx, q), "the return of Wait")
		if !errors.Is(res.err, context.Canceled) {
			t.Errorf("Wait with a cancelled context returned %v, want an error that is context.Canceled", res.err)
		}
	})
	t.Run("past its deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(bound, time.Now().Add(-time.Second))
		defer cancel()
		res := receive(bound, t, goWait(ctx, q), "the return of Wait")
		if !errors.Is(res.err, context.DeadlineExceeded) {
			t.Errorf("Wait with a context past its deadline returned %v, want an error that is context.DeadlineExceeded", res.err)
		}
	})
	if got := db.Stats().InUse; got != 0 {
		t.Errorf("db.Stats().InUse = %d after Wait returned, want 0", got)
	}
}

// AC-02-23: after Wait has returned, for a notification, for the poll interval
// and for a cancelled context, on a pool of one connection, that connection is
// back in the pool and listens on no channel.
func TestWaitGivesItsConnectionBackAndListensOnNothing(t *testing.T) {
	db := storetest.DB(t)
	bound := bounded(t)
	one := openOn(t, db, store.Options{MaxOpenConns: 1}, true)

	// The pool has one connection: the query runs on the session that Wait
	// used, or on a new one when Wait discarded it.
	check := func(t *testing.T, after string) {
		t.Helper()
		if got := one.Stats().InUse; got != 0 {
			t.Fatalf("after Wait returned for %s, db.Stats().InUse = %d, want 0: the connection is not back in the pool", after, got)
		}
		var channels int
		if err := one.QueryRowContext(bound, "SELECT count(*) FROM pg_listening_channels()").Scan(&channels); err != nil {
			t.Fatalf("after Wait returned for %s, count the channels the connection listens on: %v", after, err)
		}
		if channels != 0 {
			t.Errorf("after Wait returned for %s, its connection listens on %d channels, want 0", after, channels)
		}
		if got := one.Stats().InUse; got != 0 {
			t.Errorf("db.Stats().InUse = %d after the check, want 0", got)
		}
	}

	t.Run("the poll interval", func(t *testing.T) {
		q := queue.New(one, queue.Config{PollInterval: 100 * time.Millisecond})
		for i := range 3 {
			if err := q.Wait(bound); err != nil {
				t.Fatalf("Wait %d returned the error %v, want nil", i+1, err)
			}
			check(t, "the poll interval")
		}
	})

	t.Run("a notification", func(t *testing.T) {
		q := queue.New(one, queue.Config{PollInterval: time.Minute})
		// The jobs are enqueued through the first pool: Wait holds the only
		// connection of the other.
		res, _ := waitWhileEnqueueing(bound, t, q, db)
		if res.err != nil {
			t.Fatalf("Wait returned the error %v, want nil for a notification", res.err)
		}
		check(t, "a notification")
	})

	t.Run("a context that was cancelled before the call", func(t *testing.T) {
		q := queue.New(one, queue.Config{PollInterval: time.Minute})
		ctx, cancel := context.WithCancel(bound)
		cancel()
		res := receive(bound, t, goWait(ctx, q), "the return of Wait")
		if !errors.Is(res.err, context.Canceled) {
			t.Errorf("Wait with a cancelled context returned %v, want an error that is context.Canceled", res.err)
		}
		check(t, "a cancelled context")
	})

	t.Run("a context that is cancelled while it waits", func(t *testing.T) {
		q := queue.New(one, queue.Config{PollInterval: time.Minute})
		ctx, cancel := context.WithCancel(bound)
		defer cancel()
		done := goWait(ctx, q)
		var res waitResult
		returned := false
		tick := time.NewTicker(pollEvery)
		defer tick.Stop()
		for !returned && one.Stats().InUse == 0 {
			select {
			case res = <-done:
				returned = true
			case <-tick.C:
			case <-bound.Done():
				t.Fatal("Wait neither took a connection nor returned within the bound of the test")
			}
		}
		cancel()
		if !returned {
			res = receive(bound, t, done, "the return of Wait after its context was cancelled")
		}
		// nil is the notification of another schema that arrived first.
		if res.err != nil && !errors.Is(res.err, context.Canceled) {
			t.Errorf("Wait returned the error %v, want nil or an error that is context.Canceled", res.err)
		}
		check(t, "a context cancelled while it waited")
	})
}
