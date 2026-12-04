package queue_test

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
	"uuid"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// AC-02-1: a job enqueued in a transaction that rolls back does not exist: it
// is never returned by Claim and jobs holds no row for it.
func TestClaimNeverReturnsAJobOfARolledBackTransaction(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }() // a second rollback only reports sql.ErrTxDone
	id := enqueue(t, tx, "test.rollback", map[string]any{"n": 1}, due("q1"))
	if n := countRows(t, tx, "SELECT count(*) FROM jobs WHERE id = $1", id); n != 1 {
		t.Errorf("the enqueueing transaction sees %d rows for its job, want 1: Enqueue executes on the transaction it is given", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 0 {
		t.Errorf("the pool sees %d jobs before the commit, want 0", n)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}

	checkNoClaim(t, q, "w1")
	checkNoClaim(t, q, "w1", "q1")
	clk.Set(epoch.Add(24 * time.Hour))
	checkNoClaim(t, q, "w1")
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 0 {
		t.Errorf("jobs holds %d rows after the rollback, want 0", n)
	}
}

// AC-02-1: a job enqueued in a transaction that commits is not claimable
// before the commit and is claimed after it: Claim returns the job with the id
// that Enqueue returned, and the row is running, counted once and locked by
// the worker at the instant of the clock.
func TestClaimReturnsAJobOnceItsTransactionCommitted(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	var id uuid.UUID
	var early *queue.Job
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		id, err = queue.Enqueue(ctx, tx, "test.commit", map[string]any{"n": 1}, due("q1"))
		if err != nil {
			return fmt.Errorf("enqueue: %w", err)
		}
		// The Queue claims through the pool, outside this transaction.
		early, err = q.Claim(ctx, "w0", "q1")
		if err != nil {
			return fmt.Errorf("claim before the commit: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the enqueueing transaction failed: %v", err)
	}
	if early != nil {
		t.Fatalf("Claim returned the job %v before its transaction committed, want nil, nil", early.ID)
	}

	job := mustClaim(t, q, "w1", "q1")
	if job.ID != id {
		t.Errorf("Claim returned the job %v, want %v, the id that Enqueue returned", job.ID, id)
	}
	if job.Kind != "test.commit" || job.Queue != "q1" || job.Attempts != 1 || job.MaxAttempts != queue.DefaultMaxAttempts || job.Priority != 0 {
		t.Errorf("Claim returned %+v, want kind test.commit, queue q1, attempts 1, max attempts 5, priority 0", *job)
	}
	if !job.RunAt.Equal(epoch) {
		t.Errorf("Claim returned RunAt %v, want the stored run_at %v", job.RunAt, epoch)
	}
	checkJSON(t, "the payload of the claimed job", job.Payload, `{"n":1}`)

	row := readJob(t, db, id)
	checkState(t, "after the claim", row, "running", 1)
	checkLocked(t, "after the claim", row, "w1", epoch)
	if row.FinishedAt.Valid || row.LastError.Valid {
		t.Errorf("after the claim finished_at is %+v and last_error %+v, want both NULL", row.FinishedAt, row.LastError)
	}

	checkNoClaim(t, q, "w2", "q1")
	checkNoClaim(t, q, "w2")
}

// AC-02-1, AC-02-13: the worked example of the contract. The job is stored
// with the values given, and a claim returns them with a payload that decodes
// to the same two members.
func TestClaimReturnsTheWorkedExampleOfTheContract(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	q := queue.New(db, queue.Config{})

	var id uuid.UUID
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		id, err = queue.Enqueue(ctx, tx, "card.render",
			map[string]any{"card_id": "0192f3a1-0000-7000-8000-000000000001", "version": 3},
			queue.EnqueueOptions{Queue: "render", Priority: 5, RunAt: time.Now().Add(-time.Hour).Truncate(time.Second)})
		return err
	})
	if err != nil {
		t.Fatalf("enqueue the example: %v", err)
	}
	row := readJob(t, db, id)
	checkState(t, "the example", row, "queued", 0)
	if row.Kind != "card.render" || row.Queue != "render" || row.Priority != 5 || row.MaxAttempts != 5 || row.DedupeKey.Valid {
		t.Errorf("the example is stored as %+v, want kind card.render, queue render, priority 5, max_attempts 5 and no dedupe key", row)
	}
	checkJSON(t, "the stored payload", []byte(row.Payload), `{"card_id":"0192f3a1-0000-7000-8000-000000000001","version":3}`)

	job := mustClaim(t, q, "w1", "render")
	if job.ID != id || job.Kind != "card.render" || job.Queue != "render" || job.Attempts != 1 || job.MaxAttempts != 5 || job.Priority != 5 {
		t.Errorf("Claim returned %+v, want the example with attempts 1", *job)
	}
	checkJSON(t, "the claimed payload", job.Payload, `{"card_id":"0192f3a1-0000-7000-8000-000000000001","version":3}`)
}

// AC-02-2: calls of Claim made one after the other return the due jobs of the
// given queues in order of priority, highest first, and then of run_at. A job
// whose run_at is after the clock and a job of a queue that was not given are
// not claimed and stay untouched; without queues every queue is considered;
// several queues are ordered together.
func TestClaimOrdersByPriorityThenRunAt(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	at := func(d time.Duration) time.Time { return epoch.Add(d) }
	add := func(kind, queueName string, priority int, runAt time.Time) uuid.UUID {
		return enqueue(t, db, kind, map[string]any{"job": kind}, queue.EnqueueOptions{Queue: queueName, Priority: priority, RunAt: runAt})
	}
	a := add("test.a", "q1", 0, at(-3*time.Second))
	b := add("test.b", "q1", 5, at(-1*time.Second))
	c := add("test.c", "q1", 5, at(-2*time.Second))
	d := add("test.d", "q1", 9, at(time.Hour))
	e := add("test.e", "other", 99, at(-1*time.Second))

	wantOrder := []struct {
		name     string
		id       uuid.UUID
		kind     string
		priority int
		runAt    time.Time
	}{
		{"C", c, "test.c", 5, at(-2 * time.Second)},
		{"B", b, "test.b", 5, at(-1 * time.Second)},
		{"A", a, "test.a", 0, at(-3 * time.Second)},
	}
	for i, want := range wantOrder {
		job := mustClaim(t, q, "w", "q1")
		if job.ID != want.id {
			t.Fatalf("claim %d on q1 returned the job of kind %q, want %s (%q)", i+1, job.Kind, want.name, want.kind)
		}
		if job.Kind != want.kind || job.Queue != "q1" || job.Priority != want.priority || job.Attempts != 1 ||
			job.MaxAttempts != queue.DefaultMaxAttempts || !job.RunAt.Equal(want.runAt) {
			t.Errorf("claim %d returned %+v, want kind %q, queue q1, priority %d, attempts 1, max attempts 5 and run_at %v",
				i+1, *job, want.kind, want.priority, want.runAt)
		}
		checkJSON(t, "the payload of "+want.name, job.Payload, `{"job":"`+want.kind+`"}`)
	}
	checkNoClaim(t, q, "w", "q1")

	for name, id := range map[string]uuid.UUID{"D, which is not due": d, "E, which is on another queue": e} {
		row := readJob(t, db, id)
		checkState(t, name, row, "queued", 0)
		checkUnlocked(t, name, row)
	}

	// One microsecond before D is due it is still not claimed.
	clk.Set(at(time.Hour - time.Microsecond))
	checkNoClaim(t, q, "w", "q1")
	// A job whose run_at equals the instant is due.
	clk.Set(at(time.Hour))
	if job := mustClaim(t, q, "w", "q1"); job.ID != d {
		t.Errorf("at its run_at, Claim on q1 returned the job of kind %q, want D", job.Kind)
	}
	clk.Set(at(2 * time.Hour))
	checkNoClaim(t, q, "w", "q1")

	if job := mustClaim(t, q, "w"); job.ID != e || job.Queue != "other" {
		t.Errorf("Claim without queues returned the job of kind %q on %q, want E on other", job.Kind, job.Queue)
	}
	checkNoClaim(t, q, "w")

	// Two queues are ordered together, not queue by queue.
	clk.Set(epoch)
	add("test.z", "q5", 100, at(-time.Second))
	p := add("test.p", "q3", 1, at(-4*time.Second))
	qq := add("test.q", "q4", 7, at(-1*time.Second))
	r := add("test.r", "q3", 7, at(-2*time.Second))
	s := add("test.s", "q4", 3, at(-3*time.Second))
	for i, want := range []uuid.UUID{r, qq, s, p} {
		job := mustClaim(t, q, "w", "q3", "q4")
		if job.ID != want {
			t.Fatalf("claim %d on q3 and q4 returned the job of kind %q, want the order test.r, test.q, test.s, test.p", i+1, job.Kind)
		}
	}
	checkNoClaim(t, q, "w", "q3", "q4")
	checkNoClaim(t, q, "w", "q4", "q3")
}

// AC-02-2: with eight workers claiming at the same time, through two Queue
// values on two pools, every one of 200 due jobs is claimed exactly once, and
// every row is running, counted once and locked by the worker that got it.
func TestClaimConcurrentWorkersClaimEveryJobExactlyOnce(t *testing.T) {
	t.Parallel()
	const jobs, workers = 200, 8
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	second := openOn(t, db, store.Options{}, true)
	queues := []*queue.Queue{queue.New(db, fixedConfig(clk)), queue.New(second, fixedConfig(clk))}

	want := make(map[uuid.UUID]bool, jobs)
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		clear(want)
		for i := range jobs {
			id, err := queue.Enqueue(ctx, tx, "test.many", map[string]any{"n": i},
				queue.EnqueueOptions{Queue: "q1", Priority: i % 7, RunAt: epoch.Add(-time.Duration(i) * time.Millisecond)})
			if err != nil {
				return err
			}
			want[id] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("enqueue %d jobs: %v", jobs, err)
	}
	if len(want) != jobs {
		t.Fatalf("Enqueue returned %d distinct ids for %d jobs", len(want), jobs)
	}
	future := enqueue(t, db, "test.future", nil, queue.EnqueueOptions{Queue: "q1", Priority: 50, RunAt: epoch.Add(time.Hour)})
	elsewhere := enqueue(t, db, "test.elsewhere", nil, queue.EnqueueOptions{Queue: "other", Priority: 50, RunAt: epoch})

	type result struct {
		ids []uuid.UUID
		err error
	}
	results := make([]result, workers)
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			q := queues[i%len(queues)]
			workerID := fmt.Sprintf("w%d", i)
			<-barrier
			for {
				job, err := q.Claim(ctx, workerID, "q1")
				if err != nil {
					results[i].err = err
					return
				}
				if job == nil {
					return
				}
				results[i].ids = append(results[i].ids, job.ID)
			}
		})
	}
	close(barrier)
	wg.Wait()

	seen := make(map[uuid.UUID]int, jobs)
	total := 0
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("Claim of worker w%d returned the error %v", i, res.err)
		}
		for _, id := range res.ids {
			seen[id]++
			total++
			if !want[id] {
				t.Errorf("worker w%d claimed the job %v, which is not one of the %d due jobs of q1", i, id, jobs)
			}
		}
		if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE locked_by = $1", fmt.Sprintf("w%d", i)); n != len(res.ids) {
			t.Errorf("%d rows are locked by w%d, which claimed %d jobs", n, i, len(res.ids))
		}
	}
	if total != jobs || len(seen) != jobs {
		t.Errorf("the workers claimed %d jobs, %d of them distinct, want %d and %d", total, len(seen), jobs, jobs)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("the job %v was claimed %d times, want once", id, n)
		}
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE kind = 'test.many' AND state = 'running' AND attempts = 1"); n != jobs {
		t.Errorf("%d of the %d jobs are running with attempts 1, want all of them", n, jobs)
	}
	for name, id := range map[string]uuid.UUID{"the job that is not due": future, "the job of another queue": elsewhere} {
		checkState(t, name, readJob(t, db, id), "queued", 0)
	}
}

// AC-02-2: a Claim does not wait for a row that another transaction has
// locked: it takes the next one, or returns nil, nil.
func TestClaimSkipsALockedJob(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	first := enqueue(t, db, "test.first", nil, queue.EnqueueOptions{Queue: "q1", Priority: 9, RunAt: epoch})
	second := enqueue(t, db, "test.second", nil, queue.EnqueueOptions{Queue: "q1", Priority: 1, RunAt: epoch})

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }() // a second rollback only reports sql.ErrTxDone
	var locked uuid.UUID
	if err := tx.QueryRowContext(ctx, "SELECT id FROM jobs WHERE id = $1 FOR UPDATE", first).Scan(&locked); err != nil {
		t.Fatalf("lock the row of the first job: %v", err)
	}

	if job := mustClaim(t, q, "w1", "q1"); job.ID != second {
		t.Errorf("while the first job is locked, Claim returned the job of kind %q, want the second", job.Kind)
	}
	checkNoClaim(t, q, "w1", "q1")

	if err := tx.Rollback(); err != nil {
		t.Fatalf("release the row: %v", err)
	}
	if job := mustClaim(t, q, "w1", "q1"); job.ID != first {
		t.Errorf("after the lock was released, Claim returned the job of kind %q, want the first", job.Kind)
	}
}

// renderPayload is a payload with json tags.
type renderPayload struct {
	CardID  string `json:"card_id"`
	Version int    `json:"version"`
}

// AC-02-13: Enqueue with zero options stores the defaults of the contract and
// returns a version 7 UUID; with every option given it stores them as given.
func TestEnqueueStoresTheDefaultsAndEveryGivenOption(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)

	t.Run("zero options", func(t *testing.T) {
		id := enqueue(t, db, "test.defaults", map[string]any{"n": 1}, queue.EnqueueOptions{})
		if id[6]>>4 != 7 {
			t.Errorf("Enqueue returned the id %v of version %d, want a version 7 UUID", id, id[6]>>4)
		}
		row := readJob(t, db, id)
		checkState(t, "zero options", row, "queued", 0)
		checkUnlocked(t, "zero options", row)
		if queue.DefaultQueue != "default" || queue.DefaultMaxAttempts != 5 {
			t.Errorf("queue.DefaultQueue is %q and queue.DefaultMaxAttempts %d, want default and 5", queue.DefaultQueue, queue.DefaultMaxAttempts)
		}
		if row.Kind != "test.defaults" || row.Queue != "default" {
			t.Errorf("the row has kind %q and queue %q, want test.defaults and default", row.Kind, row.Queue)
		}
		if row.Priority != 0 || row.MaxAttempts != 5 {
			t.Errorf("the row has priority %d and max_attempts %d, want 0 and 5", row.Priority, row.MaxAttempts)
		}
		if row.DedupeKey.Valid || row.LastError.Valid || row.FinishedAt.Valid {
			t.Errorf("the row has dedupe_key %+v, last_error %+v and finished_at %+v, want all NULL", row.DedupeKey, row.LastError, row.FinishedAt)
		}
		if d := row.RunAt.Sub(row.CreatedAt); d < -time.Minute || d > time.Minute {
			t.Errorf("run_at is %v and created_at %v, want run_at to be the database's now()", row.RunAt, row.CreatedAt)
		}
		checkJSON(t, "the payload", []byte(row.Payload), `{"n":1}`)
	})

	t.Run("every option", func(t *testing.T) {
		runAt := time.Date(2027, 2, 3, 4, 5, 6, 0, time.UTC)
		id := enqueue(t, db, "test.options", map[string]any{"n": 2},
			queue.EnqueueOptions{Queue: "render", RunAt: runAt, Priority: -3, MaxAttempts: 2, DedupeKey: "d"})
		row := readJob(t, db, id)
		checkState(t, "every option", row, "queued", 0)
		if row.Queue != "render" || row.Priority != -3 || row.MaxAttempts != 2 {
			t.Errorf("the row has queue %q, priority %d and max_attempts %d, want render, -3 and 2", row.Queue, row.Priority, row.MaxAttempts)
		}
		if !row.RunAt.Equal(runAt) {
			t.Errorf("run_at is %v, want %v", row.RunAt, runAt)
		}
		if !row.DedupeKey.Valid || row.DedupeKey.V != "d" {
			t.Errorf("dedupe_key is %+v, want d", row.DedupeKey)
		}
	})

	t.Run("names of exactly 64 bytes", func(t *testing.T) {
		kind, queueName := strings.Repeat("k", queue.MaxNameLen), strings.Repeat("q", queue.MaxNameLen)
		if len(kind) != 64 {
			t.Fatalf("queue.MaxNameLen = %d, want 64", queue.MaxNameLen)
		}
		id := enqueue(t, db, kind, nil, queue.EnqueueOptions{Queue: queueName})
		if row := readJob(t, db, id); row.Kind != kind || row.Queue != queueName {
			t.Errorf("the row has kind %q and queue %q, want the 64-byte names", row.Kind, row.Queue)
		}
	})
}

// AC-02-13: Enqueue encodes a struct by its json tags, stores a jsontext.Value
// as the value it holds and a nil payload as JSON null.
func TestEnqueueEncodesItsPayload(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	tests := []struct {
		name    string
		payload any
		want    string
	}{
		{"a struct with json tags", renderPayload{CardID: "0192f3a1-0000-7000-8000-000000000001", Version: 3},
			`{"card_id":"0192f3a1-0000-7000-8000-000000000001","version":3}`},
		{"a pointer to a struct", &renderPayload{CardID: "c", Version: 1}, `{"card_id":"c","version":1}`},
		{"a map", map[string]any{"n": 1, "ok": true}, `{"n":1,"ok":true}`},
		{"a jsontext.Value", jsontext.Value(`{"b":1,"a":[true,null]}`), `{"b":1,"a":[true,null]}`},
		{"a jsontext.Value that is a scalar", jsontext.Value(`"text"`), `"text"`},
		{"nil", nil, `null`},
		{"a number", 42, `42`},
		{"a slice", []string{"a", "b"}, `["a","b"]`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id := enqueue(t, db, "test.payload", tc.payload, queue.EnqueueOptions{})
			row := readJob(t, db, id)
			checkJSON(t, "the stored payload", []byte(row.Payload), tc.want)
		})
	}

	t.Run("nil is JSON null and not SQL NULL", func(t *testing.T) {
		id := enqueue(t, db, "test.null", nil, queue.EnqueueOptions{})
		var text string
		var notNull bool
		err := db.QueryRowContext(t.Context(), "SELECT payload::text, payload IS NOT NULL FROM jobs WHERE id = $1", id).Scan(&text, &notNull)
		if err != nil {
			t.Fatalf("read the payload: %v", err)
		}
		if text != "null" || !notNull {
			t.Errorf("payload::text is %q and payload IS NOT NULL is %v, want null and true", text, notNull)
		}
	})
}

// AC-02-13: Enqueue rejects an empty or over-long kind, an over-long queue, a
// negative MaxAttempts and a payload that cannot be encoded with
// ErrInvalidArgument and the zero id, and writes no row.
func TestEnqueueRejectsInvalidArguments(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	enqueue(t, db, "test.present", nil, queue.EnqueueOptions{})
	tests := []struct {
		name    string
		kind    string
		payload any
		o       queue.EnqueueOptions
	}{
		{"an empty kind", "", map[string]any{"n": 1}, queue.EnqueueOptions{}},
		{"a kind of 65 bytes", strings.Repeat("k", 65), map[string]any{"n": 1}, queue.EnqueueOptions{}},
		{"a queue of 65 bytes", "test.bad", map[string]any{"n": 1}, queue.EnqueueOptions{Queue: strings.Repeat("q", 65)}},
		{"a negative MaxAttempts", "test.bad", map[string]any{"n": 1}, queue.EnqueueOptions{MaxAttempts: -1}},
		{"a channel as payload", "test.bad", make(chan int), queue.EnqueueOptions{}},
		{"a jsontext.Value that is not JSON", "test.bad", jsontext.Value("{"), queue.EnqueueOptions{}},
		{"an invalid payload with a dedupe key", "test.bad", make(chan int), queue.EnqueueOptions{DedupeKey: "k"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, err := queue.Enqueue(t.Context(), db, tc.kind, tc.payload, tc.o)
			if !errors.Is(err, queue.ErrInvalidArgument) {
				t.Errorf("Enqueue returned the error %v, want one that is queue.ErrInvalidArgument", err)
			}
			if id != (uuid.UUID{}) || id != uuid.Nil() {
				t.Errorf("Enqueue returned the id %v together with its error, want the zero id", id)
			}
			if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 1 {
				t.Errorf("jobs holds %d rows after the rejected call, want the 1 of before", n)
			}
		})
	}
}

// AC-02-8: a second Enqueue with the same kind and dedupe key inserts nothing,
// changes nothing and returns the id of the first job, in any state and in any
// queue; another kind and an empty key never deduplicate.
func TestEnqueueDeduplicatesByKindAndKey(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	first := enqueue(t, db, "test.dedupe", map[string]any{"n": 1},
		queue.EnqueueOptions{Queue: "q1", Priority: 3, RunAt: epoch, MaxAttempts: 2, DedupeKey: "k1"})
	before := readJob(t, db, first)
	second := enqueue(t, db, "test.dedupe", map[string]any{"n": 2},
		queue.EnqueueOptions{Queue: "q2", Priority: 8, RunAt: epoch.Add(time.Hour), MaxAttempts: 9, DedupeKey: "k1"})
	if second != first {
		t.Errorf("the second Enqueue returned %v, want the id of the first job, %v", second, first)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE kind = 'test.dedupe' AND dedupe_key = 'k1'"); n != 1 {
		t.Errorf("jobs holds %d rows for (test.dedupe, k1), want 1", n)
	}
	after := readJob(t, db, first)
	if !after.same(before) {
		t.Errorf("the second Enqueue changed the row:\n before %+v\n after  %+v", before, after)
	}
	if after.Queue != "q1" || after.Priority != 3 || after.MaxAttempts != 2 {
		t.Errorf("the row holds queue %q, priority %d, max_attempts %d, want the values of the first call", after.Queue, after.Priority, after.MaxAttempts)
	}
	checkJSON(t, "the payload of the row", []byte(after.Payload), `{"n":1}`)

	otherKind := enqueue(t, db, "test.dedupe.other", nil, queue.EnqueueOptions{Queue: "q9", RunAt: epoch, DedupeKey: "k1"})
	if otherKind == first {
		t.Errorf("the same key under another kind returned the id of the first job, want a job of its own")
	}
	otherKey := enqueue(t, db, "test.dedupe", nil, queue.EnqueueOptions{Queue: "q9", RunAt: epoch, DedupeKey: "k2"})
	if otherKey == first {
		t.Errorf("another key under the same kind returned the id of the first job, want a job of its own")
	}
	noKeyA := enqueue(t, db, "test.nokey", nil, queue.EnqueueOptions{Queue: "q9", RunAt: epoch})
	noKeyB := enqueue(t, db, "test.nokey", nil, queue.EnqueueOptions{Queue: "q9", RunAt: epoch})
	if noKeyA == noKeyB {
		t.Errorf("two calls with an empty key returned the same id %v, want two jobs", noKeyA)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE kind = 'test.nokey' AND dedupe_key IS NULL"); n != 2 {
		t.Errorf("jobs holds %d rows of kind test.nokey without a key, want 2", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 5 {
		t.Errorf("jobs holds %d rows, want 5", n)
	}

	// The key still deduplicates when its job is running, and when it is done.
	job := mustClaim(t, q, "w1", "q1")
	if job.ID != first {
		t.Fatalf("Claim on q1 returned the job of kind %q, want the deduplicated one", job.Kind)
	}
	if again := enqueue(t, db, "test.dedupe", nil, queue.EnqueueOptions{DedupeKey: "k1"}); again != first {
		t.Errorf("Enqueue with the key of a running job returned %v, want %v", again, first)
	}
	if err := q.Complete(t.Context(), first); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if again := enqueue(t, db, "test.dedupe", nil, queue.EnqueueOptions{DedupeKey: "k1"}); again != first {
		t.Errorf("Enqueue with the key of a done job returned %v, want %v", again, first)
	}
	checkState(t, "the done job after the deduplicated Enqueue", readJob(t, db, first), "done", 1)
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 5 {
		t.Errorf("jobs holds %d rows after the deduplicated calls, want 5", n)
	}
}

// AC-02-8: a key enqueued in a transaction that is rolled back is free again:
// the same call then inserts a job of its own.
func TestEnqueueDedupeKeyOfARolledBackTransactionIsFree(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	o := queue.EnqueueOptions{Queue: "q1", RunAt: epoch, DedupeKey: "k1"}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	lost := enqueue(t, tx, "test.dedupe", nil, o)
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}

	kept := enqueue(t, db, "test.dedupe", nil, o)
	if kept == lost {
		t.Errorf("Enqueue after the rollback returned %v, the id of the job that was rolled back, want a new id", kept)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 1 {
		t.Errorf("jobs holds %d rows, want 1", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE id = $1", kept); n != 1 {
		t.Errorf("jobs holds %d rows with the returned id, want 1", n)
	}
}

// AC-02-8: eight Enqueue calls with the same kind and key, made at the same
// time, return one id and leave one row.
func TestEnqueueConcurrentDuplicatesInsertOneJob(t *testing.T) {
	t.Parallel()
	const callers = 8
	db := storetest.DB(t)
	ctx := bounded(t)

	ids := make([]uuid.UUID, callers)
	errs := make([]error, callers)
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			<-barrier
			ids[i], errs[i] = queue.Enqueue(ctx, db, "test.dedupe", map[string]any{"caller": i},
				queue.EnqueueOptions{Queue: "q1", RunAt: epoch, DedupeKey: "k1"})
		})
	}
	close(barrier)
	wg.Wait()

	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("Enqueue of caller %d returned the error %v, want nil", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Errorf("caller %d got the id %v and caller 0 the id %v, want one id", i, ids[i], ids[0])
		}
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 1 {
		t.Errorf("jobs holds %d rows, want 1", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE id = $1", ids[0]); n != 1 {
		t.Errorf("jobs holds %d rows with the returned id, want 1", n)
	}
}

// AC-02-8: an Enqueue that meets the key of a transaction that is still open
// waits for it: after a commit it returns the first id, after a rollback it
// inserts its own job.
func TestEnqueueDuplicateWaitsForTheOpenTransaction(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		commit bool
	}{
		{"the first transaction commits", true},
		{"the first transaction rolls back", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.DB(t)
			ctx := bounded(t)
			o := queue.EnqueueOptions{Queue: "q1", RunAt: epoch, DedupeKey: "k1"}

			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin a transaction: %v", err)
			}
			defer func() { _ = tx.Rollback() }() // a second end only reports sql.ErrTxDone
			first := enqueue(t, tx, "test.dedupe", map[string]any{"n": 1}, o)

			type result struct {
				id  uuid.UUID
				err error
			}
			done := make(chan result, 1)
			go func() {
				id, err := queue.Enqueue(ctx, db, "test.dedupe", map[string]any{"n": 2}, o)
				done <- result{id, err}
			}()

			if tc.commit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil {
				t.Fatalf("end the first transaction: %v", err)
			}
			res := receive(ctx, t, done, "the second Enqueue")
			if res.err != nil {
				t.Fatalf("the second Enqueue returned the error %v, want nil", res.err)
			}
			if tc.commit && res.id != first {
				t.Errorf("the second Enqueue returned %v, want the id of the committed job, %v", res.id, first)
			}
			if !tc.commit && (res.id == first || res.id == (uuid.UUID{})) {
				t.Errorf("the second Enqueue returned %v, want a new id: the first job, %v, was rolled back", res.id, first)
			}
			if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 1 {
				t.Errorf("jobs holds %d rows, want 1", n)
			}
			if n := countRows(t, db, "SELECT count(*) FROM jobs WHERE id = $1", res.id); n != 1 {
				t.Errorf("jobs holds %d rows with the returned id, want 1", n)
			}
		})
	}
}

// AC-02-3: Fail re-queues a job with a run_at that grows by the backoff, 1s,
// 2s and 4s after the clock for base 2s without jitter, until its attempts
// reach max_attempts; then the job is dead with its last error and is never
// claimed again.
func TestFailRequeuesWithGrowingRunAtUntilTheJobIsDead(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	id := enqueue(t, db, "test.fail", map[string]any{"n": 1}, queue.EnqueueOptions{Queue: "q1", RunAt: epoch, MaxAttempts: 4})
	delays := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

	for k := 1; k <= 3; k++ {
		what := fmt.Sprintf("after failure %d", k)
		job := mustClaim(t, q, "w1", "q1")
		if job.ID != id || job.Attempts != k {
			t.Fatalf("claim %d returned the job %v with attempts %d, want %v with attempts %d", k, job.ID, job.Attempts, id, k)
		}
		checkState(t, fmt.Sprintf("during attempt %d", k), readJob(t, db, id), "running", k)

		now := clk.Now()
		if err := q.Fail(ctx, id, fmt.Errorf("boom %d", k)); err != nil {
			t.Fatalf("Fail %d returned the error %v, want nil", k, err)
		}
		row := readJob(t, db, id)
		checkState(t, what, row, "queued", k)
		checkUnlocked(t, what, row)
		checkLastError(t, what, row, fmt.Sprintf("boom %d", k))
		if row.FinishedAt.Valid {
			t.Errorf("%s: finished_at is %v, want NULL", what, row.FinishedAt.V)
		}
		next := now.Add(delays[k-1])
		if !row.RunAt.Equal(next) {
			t.Errorf("%s: run_at is %v, want the clock plus %v, %v", what, row.RunAt, delays[k-1], next)
		}

		// Not before the clock has reached the new run_at.
		checkNoClaim(t, q, "w1", "q1")
		clk.Set(next.Add(-time.Microsecond))
		checkNoClaim(t, q, "w1", "q1")
		clk.Set(next)
	}

	job := mustClaim(t, q, "w1", "q1")
	if job.ID != id || job.Attempts != 4 || job.MaxAttempts != 4 {
		t.Fatalf("claim 4 returned the job %v with attempts %d of %d, want %v with attempts 4 of 4", job.ID, job.Attempts, job.MaxAttempts, id)
	}
	runAt := readJob(t, db, id).RunAt
	clk.Set(clk.Now().Add(3 * time.Second))
	died := clk.Now()
	if err := q.Fail(ctx, id, errors.New("boom 4")); err != nil {
		t.Fatalf("Fail 4 returned the error %v, want nil", err)
	}
	row := readJob(t, db, id)
	checkState(t, "after failure 4", row, "dead", 4)
	checkUnlocked(t, "after failure 4", row)
	checkLastError(t, "after failure 4", row, "boom 4")
	checkTime(t, "finished_at of the dead job", row.FinishedAt, died)
	if !row.RunAt.Equal(runAt) {
		t.Errorf("run_at of the dead job is %v, want it unchanged, %v", row.RunAt, runAt)
	}

	for _, later := range []time.Duration{time.Second, time.Hour, 10 * 365 * 24 * time.Hour} {
		clk.Set(died.Add(later))
		checkNoClaim(t, q, "w1", "q1")
		checkNoClaim(t, q, "w1")
	}
	checkState(t, "the dead job, years later", readJob(t, db, id), "dead", 4)
}

// AC-02-3: the delay of Fail is Backoff(attempts, BaseBackoff, MaxBackoff, j)
// with j one value of Config.Jitter, and it stops growing at MaxBackoff.
func TestFailDelaysByBackoffWithTheJitterOfTheConfig(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	cfg := fixedConfig(clk)
	cfg.Jitter = func() float64 { return 0.5 }
	cfg.MaxBackoff = 6 * time.Second
	q := queue.New(db, cfg)

	id := enqueue(t, db, "test.jitter", nil, queue.EnqueueOptions{Queue: "q1", RunAt: epoch, MaxAttempts: 6})
	// Nominal 2s, 4s, 6s, 6s, 6s; scaled by 0.5 + 0.5/2.
	want := []time.Duration{1500 * time.Millisecond, 3 * time.Second, 4500 * time.Millisecond, 4500 * time.Millisecond, 4500 * time.Millisecond}
	for k, delay := range want {
		attempt := k + 1
		if b := queue.Backoff(attempt, 2*time.Second, 6*time.Second, 0.5); b != delay {
			t.Fatalf("Backoff(%d, 2s, 6s, 0.5) = %v, want %v", attempt, b, delay)
		}
		job := mustClaim(t, q, "w1", "q1")
		if job.Attempts != attempt {
			t.Fatalf("claim %d returned attempts %d", attempt, job.Attempts)
		}
		now := clk.Now()
		if err := q.Fail(ctx, id, errBoom); err != nil {
			t.Fatalf("Fail %d returned the error %v, want nil", attempt, err)
		}
		row := readJob(t, db, id)
		checkState(t, fmt.Sprintf("after failure %d", attempt), row, "queued", attempt)
		if !row.RunAt.Equal(now.Add(delay)) {
			t.Errorf("after failure %d run_at is %v, want the clock plus %v, %v", attempt, row.RunAt, delay, now.Add(delay))
		}
		clk.Set(row.RunAt)
	}
}

// AC-02-3: a cause that wraps ErrPermanent makes the job dead at once,
// whatever its attempts.
func TestFailWithAPermanentCauseKillsTheJobAtOnce(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	id := enqueue(t, db, "test.permanent", nil, due("q1"))
	job := mustClaim(t, q, "w1", "q1")
	if job.ID != id || job.MaxAttempts != queue.DefaultMaxAttempts {
		t.Fatalf("Claim returned %+v, want the job with the default attempts", *job)
	}
	clk.Set(epoch.Add(7 * time.Second))
	cause := fmt.Errorf("bad input: %w", queue.ErrPermanent)
	if err := q.Fail(ctx, id, cause); err != nil {
		t.Fatalf("Fail returned the error %v, want nil", err)
	}
	row := readJob(t, db, id)
	checkState(t, "after the permanent failure", row, "dead", 1)
	checkUnlocked(t, "after the permanent failure", row)
	checkLastError(t, "after the permanent failure", row, cause.Error())
	checkTime(t, "finished_at of the dead job", row.FinishedAt, epoch.Add(7*time.Second))
	if !row.RunAt.Equal(epoch) {
		t.Errorf("run_at of the dead job is %v, want it unchanged, %v", row.RunAt, epoch)
	}
	clk.Set(epoch.Add(24 * time.Hour))
	checkNoClaim(t, q, "w1", "q1")
}

// AC-02-3: Complete marks a running job done at the instant of the clock and
// releases its lock; attempts and last_error keep their values, and the job is
// not claimed again.
func TestCompleteMarksTheJobDone(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	id := enqueue(t, db, "test.complete", nil, due("q1"))
	mustClaim(t, q, "w1", "q1")
	if err := q.Fail(ctx, id, errors.New("first try")); err != nil {
		t.Fatalf("Fail returned the error %v, want nil", err)
	}
	clk.Set(epoch.Add(time.Minute))
	if job := mustClaim(t, q, "w1", "q1"); job.ID != id || job.Attempts != 2 {
		t.Fatalf("the second claim returned %+v, want the job with attempts 2", *job)
	}
	clk.Set(epoch.Add(2 * time.Minute))
	if err := q.Complete(ctx, id); err != nil {
		t.Fatalf("Complete returned the error %v, want nil", err)
	}
	row := readJob(t, db, id)
	checkState(t, "after Complete", row, "done", 2)
	checkUnlocked(t, "after Complete", row)
	checkLastError(t, "after Complete", row, "first try")
	checkTime(t, "finished_at of the done job", row.FinishedAt, epoch.Add(2*time.Minute))

	clk.Set(epoch.Add(24 * time.Hour))
	checkNoClaim(t, q, "w1", "q1")
	checkNoClaim(t, q, "w1")
}

// AC-02-3, AC-02-5: a zero or negative duration of Config takes its default:
// the first backoff is half of 2s without jitter, and a lock expires after 5m.
func TestQueueConfigZeroDurationsTakeTheDefaults(t *testing.T) {
	t.Parallel()
	configs := []struct {
		name string
		cfg  queue.Config
	}{
		{"zero durations", queue.Config{}},
		{"negative durations", queue.Config{VisibilityTimeout: -time.Second, PollInterval: -time.Second, BaseBackoff: -time.Second, MaxBackoff: -time.Second}},
	}
	for _, tc := range configs {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.DB(t)
			ctx := bounded(t)
			clk := newClock(epoch)
			tc.cfg.Now, tc.cfg.Jitter = clk.Now, zeroJitter
			q := queue.New(db, tc.cfg)

			id := enqueue(t, db, "test.default", nil, queue.EnqueueOptions{Queue: "q1", RunAt: epoch, MaxAttempts: 20})
			wantDelays := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second,
				32 * time.Second, 64 * time.Second, 128 * time.Second, 150 * time.Second, 150 * time.Second}
			for k, delay := range wantDelays {
				mustClaim(t, q, "w1", "q1")
				now := clk.Now()
				if err := q.Fail(ctx, id, errBoom); err != nil {
					t.Fatalf("Fail %d returned the error %v, want nil", k+1, err)
				}
				row := readJob(t, db, id)
				if !row.RunAt.Equal(now.Add(delay)) {
					t.Fatalf("after failure %d run_at is %v after the clock, want %v: base 2s and max 5m by default", k+1, row.RunAt.Sub(now), delay)
				}
				clk.Set(row.RunAt)
			}

			job := mustClaim(t, q, "w1", "q1")
			now := clk.Now()
			setLockedAt(t, db, job.ID, now.Add(-5*time.Minute))
			if n, err := q.Sweep(ctx); err != nil || n != 0 {
				t.Errorf("Sweep of a lock that is exactly 5m old returned %d, %v, want 0, nil", n, err)
			}
			setLockedAt(t, db, job.ID, now.Add(-5*time.Minute-time.Second))
			if n, err := q.Sweep(ctx); err != nil || n != 1 {
				t.Errorf("Sweep of a lock that is 5m1s old returned %d, %v, want 1, nil", n, err)
			}
		})
	}
}

// AC-02-14: Complete and Fail return ErrNotRunning for an unknown id and for a
// queued, a done and a dead job, and leave the row as it was.
func TestCompleteAndFailReturnErrNotRunningForAJobThatIsNotRunning(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	queued := enqueue(t, db, "test.queued", nil, due("q-queued"))

	done := enqueue(t, db, "test.done", nil, due("q-done"))
	mustClaim(t, q, "w1", "q-done")
	if err := q.Complete(ctx, done); err != nil {
		t.Fatalf("Complete of the running job: %v", err)
	}

	dead := enqueue(t, db, "test.dead", nil, due("q-dead"))
	mustClaim(t, q, "w1", "q-dead")
	if err := q.Fail(ctx, dead, fmt.Errorf("fatal: %w", queue.ErrPermanent)); err != nil {
		t.Fatalf("Fail of the running job: %v", err)
	}

	requeued := enqueue(t, db, "test.requeued", nil, due("q-requeued"))
	mustClaim(t, q, "w1", "q-requeued")
	if err := q.Fail(ctx, requeued, errors.New("again")); err != nil {
		t.Fatalf("Fail of the running job: %v", err)
	}

	clk.Set(epoch.Add(time.Hour))
	tests := []struct {
		name  string
		id    uuid.UUID
		state string // "" when there is no row
	}{
		{"an unknown id", uuid.NewV7(), ""},
		{"the zero id", uuid.UUID{}, ""},
		{"a queued job", queued, "queued"},
		{"a job that was failed and is queued again", requeued, "queued"},
		{"a done job", done, "done"},
		{"a dead job", dead, "dead"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var before jobRow
			if tc.state != "" {
				before = readJob(t, db, tc.id)
				if before.State != tc.state {
					t.Fatalf("the job is %q before the calls, want %q", before.State, tc.state)
				}
			}
			total := countRows(t, db, "SELECT count(*) FROM jobs")

			if err := q.Complete(ctx, tc.id); !errors.Is(err, queue.ErrNotRunning) {
				t.Errorf("Complete returned the error %v, want one that is queue.ErrNotRunning", err)
			}
			if err := q.Fail(ctx, tc.id, errBoom); !errors.Is(err, queue.ErrNotRunning) {
				t.Errorf("Fail returned the error %v, want one that is queue.ErrNotRunning", err)
			}
			if err := q.Fail(ctx, tc.id, fmt.Errorf("fatal: %w", queue.ErrPermanent)); !errors.Is(err, queue.ErrNotRunning) {
				t.Errorf("Fail with a permanent cause returned the error %v, want one that is queue.ErrNotRunning", err)
			}

			if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != total {
				t.Errorf("jobs holds %d rows after the calls, want %d as before", n, total)
			}
			if tc.state != "" {
				if after := readJob(t, db, tc.id); !after.same(before) {
					t.Errorf("the calls changed the row:\n before %+v\n after  %+v", before, after)
				}
			}
		})
	}
}

// AC-02-14: Claim rejects an empty worker id with ErrInvalidArgument and
// claims nothing.
func TestClaimRejectsAnEmptyWorkerID(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))
	id := enqueue(t, db, "test.claim", nil, due("q1"))

	for _, queues := range [][]string{{"q1"}, nil} {
		job, err := q.Claim(t.Context(), "", queues...)
		if !errors.Is(err, queue.ErrInvalidArgument) {
			t.Errorf("Claim(\"\", %q) returned the error %v, want one that is queue.ErrInvalidArgument", queues, err)
		}
		if job != nil {
			t.Errorf("Claim(\"\", %q) returned the job %v together with its error, want nil", queues, job.ID)
		}
	}
	row := readJob(t, db, id)
	checkState(t, "after the rejected claims", row, "queued", 0)
	checkUnlocked(t, "after the rejected claims", row)
}

// AC-02-14: last_error is the text of the cause with invalid UTF-8 replaced by
// U+FFFD and NUL bytes removed, cut to its longest prefix of whole runes of at
// most 1024 bytes; a nil cause is stored as its fixed text and the job is
// treated as after any other failure.
func TestFailStoresTheTextOfTheCause(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	if queue.MaxErrorLen != 1024 {
		t.Fatalf("queue.MaxErrorLen = %d, want 1024", queue.MaxErrorLen)
	}
	long := strings.Repeat("é", 1000) // 2000 bytes
	tests := []struct {
		name  string
		cause error
		want  string
	}{
		{"a short text", errors.New("boom"), "boom"},
		{"a wrapped error", fmt.Errorf("render card: %w", errBoom), "render card: " + errBoom.Error()},
		{"exactly 1024 bytes", errors.New(strings.Repeat("x", 1024)), strings.Repeat("x", 1024)},
		{"1025 bytes", errors.New(strings.Repeat("x", 1025)), strings.Repeat("x", 1024)},
		{"2000 bytes of two-byte runes", errors.New(long), strings.Repeat("é", 512)},
		{"a cut that would split a rune", errors.New("a" + long), "a" + strings.Repeat("é", 511)},
		{"a NUL byte and invalid UTF-8", errors.New("a\x00b\xffc"), "ab�c"},
		{"a nil cause", nil, "queue: failed without a cause"},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			queueName := fmt.Sprintf("q-%d", i)
			id := enqueue(t, db, "test.text", nil, due(queueName))
			mustClaim(t, q, "w1", queueName)
			if err := q.Fail(ctx, id, tc.cause); err != nil {
				t.Fatalf("Fail returned the error %v, want nil", err)
			}
			row := readJob(t, db, id)
			checkState(t, "after Fail", row, "queued", 1)
			if !row.LastError.Valid {
				t.Fatalf("last_error is NULL, want %q", tc.want)
			}
			got := row.LastError.V
			if got != tc.want {
				t.Errorf("last_error is %d bytes, %q, want %d bytes, %q", len(got), got, len(tc.want), tc.want)
			}
			if len(got) > queue.MaxErrorLen {
				t.Errorf("last_error is %d bytes, want at most %d", len(got), queue.MaxErrorLen)
			}
			if !utf8.ValidString(got) {
				t.Errorf("last_error is not valid UTF-8: %q", got)
			}
		})
	}

	t.Run("a nil cause on the last attempt", func(t *testing.T) {
		id := enqueue(t, db, "test.text", nil, queue.EnqueueOptions{Queue: "q-last", RunAt: epoch, MaxAttempts: 1})
		mustClaim(t, q, "w1", "q-last")
		if err := q.Fail(ctx, id, nil); err != nil {
			t.Fatalf("Fail returned the error %v, want nil", err)
		}
		row := readJob(t, db, id)
		checkState(t, "after Fail", row, "dead", 1)
		checkLastError(t, "after Fail", row, "queue: failed without a cause")
	})
}

// AC-02-14: when the context has ended, Claim, Complete, Fail and Sweep return
// its error and change nothing.
func TestQueueCallsReturnTheErrorOfAnEndedContext(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	queued := enqueue(t, db, "test.queued", nil, due("q1"))
	runningID := enqueue(t, db, "test.running", nil, due("q2"))
	mustClaim(t, q, "w1", "q2")
	setLockedAt(t, db, runningID, epoch.Add(-time.Hour))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	job, err := q.Claim(ctx, "w1", "q1")
	if !errors.Is(err, context.Canceled) || job != nil {
		t.Errorf("Claim with a cancelled context returned %v, %v, want nil and an error that is context.Canceled", job, err)
	}
	if err := q.Complete(ctx, runningID); !errors.Is(err, context.Canceled) {
		t.Errorf("Complete with a cancelled context returned %v, want an error that is context.Canceled", err)
	}
	if err := q.Fail(ctx, runningID, errBoom); !errors.Is(err, context.Canceled) {
		t.Errorf("Fail with a cancelled context returned %v, want an error that is context.Canceled", err)
	}
	if _, err := q.Sweep(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Sweep with a cancelled context returned %v, want an error that is context.Canceled", err)
	}

	checkState(t, "the queued job", readJob(t, db, queued), "queued", 0)
	row := readJob(t, db, runningID)
	checkState(t, "the running job", row, "running", 1)
	checkLocked(t, "the running job", row, "w1", epoch.Add(-time.Hour))
}
