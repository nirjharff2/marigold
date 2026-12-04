package queue_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// workerEnv is what a worker test starts from: a migrated schema, a Queue on a
// fixed clock with a poll interval of 50 ms, and a JSON logger over a buffer.
type workerEnv struct {
	db    *sql.DB
	bound context.Context
	clk   *clock
	q     *queue.Queue
	log   *slog.Logger
	buf   *logBuffer
}

func newWorkerEnv(t *testing.T) *workerEnv {
	t.Helper()
	e := &workerEnv{db: storetest.DB(t), bound: bounded(t), clk: newClock(epoch)}
	e.q = queue.New(e.db, fixedConfig(e.clk))
	e.log, e.buf = jsonLogger()
	return e
}

// marked returns a payload that holds the marker no log line may hold.
func marked(n int) map[string]any {
	return map[string]any{"n": n, "note": payloadMarker}
}

// AC-02-7, AC-02-17: cancelling the context of Run while a handler runs lets
// that handler finish on a context that is not cancelled and completes its
// job; no further job is claimed and Run returns nil. No log record of the
// worker holds a payload and every one carries the worker id.
func TestWorkerStopLetsTheRunningHandlerFinishAndClaimsNoFurtherJob(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	a := enqueue(t, e.db, "test.block", marked(1), due("q1"))
	b := enqueue(t, e.db, "test.block", marked(2), due("q1"))

	var calls atomic.Int32
	started := make(chan uuid.UUID, 8)
	release := make(chan struct{})
	seen := make(chan error, 8)
	w := queue.NewWorker(e.q, "w-stop", e.log, "q1")
	w.Handle("test.block", func(ctx context.Context, job *queue.Job) error {
		calls.Add(1)
		started <- job.ID
		<-release
		seen <- ctx.Err()
		return nil
	})

	run := start(t, e.bound, w.Run)
	handled := receive(e.bound, t, started, "the start of the handler")
	run.cancel()
	close(release)
	if err := run.join(); err != nil {
		t.Errorf("Run returned the error %v after its context was cancelled, want nil", err)
	}

	if got := calls.Load(); got != 1 {
		t.Errorf("the handler ran %d times, want exactly once: no job is claimed after the cancellation", got)
	}
	if err := receive(e.bound, t, seen, "the end of the handler"); err != nil {
		t.Errorf("the context of the handler had the error %v after the context of Run was cancelled, want nil", err)
	}
	other := b
	if handled == b {
		other = a
	} else if handled != a {
		t.Fatalf("the handler received the job %v, want one of the two that were enqueued", handled)
	}
	row := readJob(t, e.db, handled)
	checkState(t, "the job whose handler finished", row, "done", 1)
	checkUnlocked(t, "the job whose handler finished", row)
	row = readJob(t, e.db, other)
	checkState(t, "the job that was not claimed", row, "queued", 0)
	checkUnlocked(t, "the job that was not claimed", row)

	checkWorkerLog(t, e.buf, "w-stop")
}

// AC-02-7: a Run whose context is cancelled while it waits for work returns
// nil; a Run whose context has ended before the call returns nil and claims
// nothing, for every way the context ends.
func TestWorkerRunReturnsNilWhenItsContextEnds(t *testing.T) {
	t.Parallel()

	t.Run("cancelled while it waits", func(t *testing.T) {
		e := newWorkerEnv(t)
		handled := make(chan uuid.UUID, 8)
		w := queue.NewWorker(e.q, "w-idle", nil, "q1")
		w.Handle("test.ok", func(_ context.Context, job *queue.Job) error {
			handled <- job.ID
			return nil
		})
		first := enqueue(t, e.db, "test.ok", marked(1), due("q1"))
		run := start(t, e.bound, w.Run)
		if got := receive(e.bound, t, handled, "the handling of the first job"); got != first {
			t.Fatalf("the handler received the job %v, want %v", got, first)
		}
		// Nothing else is due: the worker waits.
		waitFor(e.bound, t, "the completion of the first job", func() bool { return readJob(t, e.db, first).State == "done" })
		run.stop(t)

		late := enqueue(t, e.db, "test.ok", marked(2), due("q1"))
		checkState(t, "a job enqueued after Run returned", readJob(t, e.db, late), "queued", 0)
		if len(handled) != 0 {
			t.Errorf("the handler ran again after Run returned")
		}
	})

	ended := []struct {
		name string
		ctx  func(parent context.Context) (context.Context, context.CancelFunc)
	}{
		{"cancelled before the call", func(parent context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(parent)
			cancel()
			return ctx, cancel
		}},
		{"past its deadline before the call", func(parent context.Context) (context.Context, context.CancelFunc) {
			return context.WithDeadline(parent, time.Now().Add(-time.Second))
		}},
	}
	for _, tc := range ended {
		t.Run(tc.name, func(t *testing.T) {
			e := newWorkerEnv(t)
			var calls atomic.Int32
			w := queue.NewWorker(e.q, "w-ended", e.log, "q1")
			w.Handle("test.ok", func(context.Context, *queue.Job) error {
				calls.Add(1)
				return nil
			})
			id := enqueue(t, e.db, "test.ok", marked(1), due("q1"))
			ctx, cancel := tc.ctx(e.bound)
			defer cancel()

			done := make(chan error, 1)
			go func() { done <- w.Run(ctx) }()
			if err := receive(e.bound, t, done, "the return of Run"); err != nil {
				t.Errorf("Run with an ended context returned the error %v, want nil", err)
			}
			if got := calls.Load(); got != 0 {
				t.Errorf("the handler ran %d times, want 0: Run claims nothing when its context has ended", got)
			}
			checkState(t, "the job", readJob(t, e.db, id), "queued", 0)
			checkWorkerLog(t, e.buf, "w-ended")
		})
	}
}

// AC-02-7, AC-02-17: a handler that panics does not end Run: its job is failed
// with the text "queue: handler panic: " and fmt.Sprint of the recovered
// value, which is not a permanent failure whatever the value, and the worker
// goes on to the next job. The failed job is one log record at level WARN with
// job_id, kind, queue, attempt and error.
func TestWorkerRecoversAPanickingHandlerAndKeepsRunning(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	panics := []struct {
		kind  string
		value any
		want  string
	}{
		{"test.panic", "kaboom", "queue: handler panic: kaboom"},
		{"test.panic.int", 42, "queue: handler panic: 42"},
		{"test.panic.error", errors.New("bad state"), "queue: handler panic: bad state"},
		{"test.panic.permanent", queue.ErrPermanent, "queue: handler panic: queue: permanent failure"},
	}
	w := queue.NewWorker(e.q, "w-panic", e.log, "q1")
	ids := make([]uuid.UUID, len(panics))
	for i, p := range panics {
		w.Handle(p.kind, func(context.Context, *queue.Job) error { panic(p.value) })
		ids[i] = enqueue(t, e.db, p.kind, marked(i), queue.EnqueueOptions{Queue: "q1", Priority: 100 - i, RunAt: epoch})
	}
	ok := make(chan uuid.UUID, 8)
	w.Handle("test.ok", func(_ context.Context, job *queue.Job) error {
		ok <- job.ID
		return nil
	})
	last := enqueue(t, e.db, "test.ok", marked(99), queue.EnqueueOptions{Queue: "q1", Priority: 0, RunAt: epoch})

	run := start(t, e.bound, w.Run)
	if got := receive(e.bound, t, ok, "the handling of the job after the panics"); got != last {
		t.Fatalf("the handler of test.ok received the job %v, want %v", got, last)
	}
	run.stop(t)

	lines := checkWorkerLog(t, e.buf, "w-panic")
	for i, p := range panics {
		row := readJob(t, e.db, ids[i])
		checkState(t, "the job of "+p.kind, row, "queued", 1)
		checkUnlocked(t, "the job of "+p.kind, row)
		checkLastError(t, "the job of "+p.kind, row, p.want)
		if !row.RunAt.Equal(epoch.Add(time.Second)) {
			t.Errorf("the job of %s has run_at %v, want the clock plus the first backoff, %v", p.kind, row.RunAt, epoch.Add(time.Second))
		}
		checkFailureRecord(t, lines, ids[i], p.kind, "q1", 1)
	}
	row := readJob(t, e.db, last)
	checkState(t, "the job after the panics", row, "done", 1)
	checkUnlocked(t, "the job after the panics", row)
}

// AC-02-7: Run processes one job at a time, each with the handler of its kind,
// in the order in which Claim returns them, and claims the next without
// waiting.
func TestWorkerHandlesJobsOneAtATimeInClaimOrder(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	const jobs = 6

	var (
		mu      sync.Mutex
		order   []int
		kinds   []string
		active  int
		overlap bool
	)
	finished := make(chan struct{}, jobs*2)
	handler := func(kind string) queue.Handler {
		return func(_ context.Context, job *queue.Job) error {
			mu.Lock()
			active++
			if active > 1 {
				overlap = true
			}
			order = append(order, job.Priority)
			if job.Kind != kind {
				kinds = append(kinds, fmt.Sprintf("the handler of %s received a job of kind %s", kind, job.Kind))
			}
			mu.Unlock()

			// Give a second handler, if there were one, the chance to start.
			for range 20 {
				runtime.Gosched()
			}

			mu.Lock()
			active--
			mu.Unlock()
			finished <- struct{}{}
			return nil
		}
	}
	w := queue.NewWorker(e.q, "w-order", nil, "q1", "q2")
	w.Handle("test.even", handler("test.even"))
	w.Handle("test.odd", handler("test.odd"))

	ids := make([]uuid.UUID, jobs)
	for i := range jobs {
		kind, queueName := "test.even", "q1"
		if i%2 == 1 {
			kind, queueName = "test.odd", "q2"
		}
		ids[i] = enqueue(t, e.db, kind, marked(i), queue.EnqueueOptions{Queue: queueName, Priority: i, RunAt: epoch})
	}
	ignored := enqueue(t, e.db, "test.even", marked(-1), queue.EnqueueOptions{Queue: "q-elsewhere", Priority: 50, RunAt: epoch})

	run := start(t, e.bound, w.Run)
	for range jobs {
		receive(e.bound, t, finished, "the handling of a job")
	}
	run.stop(t)

	mu.Lock()
	defer mu.Unlock()
	if want := []int{5, 4, 3, 2, 1, 0}; !slices.Equal(order, want) {
		t.Errorf("the handlers received the jobs with the priorities %v, want %v: highest first, both queues together", order, want)
	}
	if overlap {
		t.Errorf("two handlers ran at the same time, want one job at a time")
	}
	for _, problem := range kinds {
		t.Error(problem)
	}
	for i, id := range ids {
		checkState(t, fmt.Sprintf("job %d", i), readJob(t, e.db, id), "done", 1)
	}
	checkState(t, "the job of a queue the worker does not work", readJob(t, e.db, ignored), "queued", 0)
}

// AC-02-16, AC-02-17: a job whose kind has no handler is failed permanently
// after one attempt, with the fixed text, and logged as a failed job.
func TestWorkerFailsAJobOfAnUnknownKindPermanently(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	const want = "queue: permanent failure: queue: no handler for this kind"
	if got := queue.ErrPermanent.Error() + ": " + queue.ErrUnknownKind.Error(); got != want {
		t.Fatalf("the texts of ErrPermanent and ErrUnknownKind join to %q, want %q", got, want)
	}

	var calls atomic.Int32
	w := queue.NewWorker(e.q, "w-unknown", e.log, "q1")
	w.Handle("test.other", func(context.Context, *queue.Job) error {
		calls.Add(1)
		return nil
	})
	id := enqueue(t, e.db, "test.nobody", marked(1), due("q1"))

	run := start(t, e.bound, w.Run)
	waitFor(e.bound, t, "the death of the job of an unknown kind", func() bool { return readJob(t, e.db, id).State == "dead" })
	run.stop(t)

	row := readJob(t, e.db, id)
	checkState(t, "the job of an unknown kind", row, "dead", 1)
	checkUnlocked(t, "the job of an unknown kind", row)
	checkLastError(t, "the job of an unknown kind", row, want)
	checkTime(t, "finished_at of the job of an unknown kind", row.FinishedAt, epoch)
	if got := calls.Load(); got != 0 {
		t.Errorf("the handler of another kind ran %d times, want 0", got)
	}
	checkFailureRecord(t, checkWorkerLog(t, e.buf, "w-unknown"), id, "test.nobody", "q1", 1)
}

// AC-02-16, AC-02-17: a handler that returns an error fails its job: it is
// queued again with the text of the error and a run_at after the clock, or
// dead at once when the error wraps ErrPermanent.
func TestWorkerFailsAJobWhoseHandlerReturnsAnError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		err       error
		state     string
		lastError string
	}{
		{"an error", errors.New("try later"), "queued", "try later"},
		{"an error that wraps ErrPermanent", fmt.Errorf("no: %w", queue.ErrPermanent), "dead", "no: queue: permanent failure"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newWorkerEnv(t)
			var calls atomic.Int32
			returned := make(chan struct{}, 8)
			w := queue.NewWorker(e.q, "w-error", e.log, "q1")
			w.Handle("test.fail", func(context.Context, *queue.Job) error {
				calls.Add(1)
				returned <- struct{}{}
				return tc.err
			})
			id := enqueue(t, e.db, "test.fail", marked(1), due("q1"))

			run := start(t, e.bound, w.Run)
			receive(e.bound, t, returned, "the call of the handler")
			waitFor(e.bound, t, "the recording of the failure", func() bool { return readJob(t, e.db, id).State != "running" })
			run.stop(t)

			row := readJob(t, e.db, id)
			checkState(t, "the failed job", row, tc.state, 1)
			checkUnlocked(t, "the failed job", row)
			checkLastError(t, "the failed job", row, tc.lastError)
			if tc.state == "queued" {
				if !row.RunAt.Equal(epoch.Add(time.Second)) {
					t.Errorf("run_at of the re-queued job is %v, want the clock plus the first backoff, %v", row.RunAt, epoch.Add(time.Second))
				}
				if row.FinishedAt.Valid {
					t.Errorf("finished_at of the re-queued job is %v, want NULL", row.FinishedAt.V)
				}
			} else {
				checkTime(t, "finished_at of the dead job", row.FinishedAt, epoch)
			}
			// The clock stands still, so a re-queued job is not due again.
			if got := calls.Load(); got != 1 {
				t.Errorf("the handler ran %d times, want once", got)
			}
			checkFailureRecord(t, checkWorkerLog(t, e.buf, "w-error"), id, "test.fail", "q1", 1)
		})
	}
}

// ctxKey is the key of the value that the context of Run carries in the tests.
type ctxKey struct{}

// AC-02-16: a handler receives the claimed job, with its kind, queue,
// priority, attempts and payload, and a context that keeps the values of the
// context of Run and ends at the latest one visibility timeout later.
func TestWorkerHandlerReceivesTheClaimedJobAndADerivedContext(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	type call struct {
		job         queue.Job
		value       any
		deadline    time.Time
		hasDeadline bool
		at          time.Time
		err         error
	}
	calls := make(chan call, 8)
	w := queue.NewWorker(e.q, "w-fields", e.log, "q1")
	w.Handle("test.fields", func(ctx context.Context, job *queue.Job) error {
		c := call{job: *job, value: ctx.Value(ctxKey{}), at: time.Now(), err: ctx.Err()}
		c.job.Payload = slices.Clone(job.Payload)
		c.deadline, c.hasDeadline = ctx.Deadline()
		calls <- c
		return nil
	})
	runAt := epoch.Add(-90 * time.Second)
	id := enqueue(t, e.db, "test.fields", map[string]any{"card_id": "c-1", "version": 3, "note": payloadMarker},
		queue.EnqueueOptions{Queue: "q1", Priority: 7, MaxAttempts: 3, RunAt: runAt})

	run := start(t, context.WithValue(e.bound, ctxKey{}, "carried"), w.Run)
	got := receive(e.bound, t, calls, "the call of the handler")
	waitFor(e.bound, t, "the completion of the job", func() bool { return readJob(t, e.db, id).State == "done" })
	run.stop(t)

	job := got.job
	if job.ID != id || job.Kind != "test.fields" || job.Queue != "q1" || job.Priority != 7 || job.MaxAttempts != 3 || job.Attempts != 1 {
		t.Errorf("the handler received %+v, want the job %v of kind test.fields on q1 with priority 7, max attempts 3 and attempts 1", job, id)
	}
	if !job.RunAt.Equal(runAt) {
		t.Errorf("the handler received RunAt %v, want %v", job.RunAt, runAt)
	}
	checkJSON(t, "the payload the handler received", job.Payload, `{"card_id":"c-1","version":3,"note":"`+payloadMarker+`"}`)
	if got.value != "carried" {
		t.Errorf("the context of the handler holds the value %v, want the value of the context of Run", got.value)
	}
	if got.err != nil {
		t.Errorf("the context of the handler had the error %v when the handler started, want nil", got.err)
	}
	if !got.hasDeadline {
		t.Errorf("the context of the handler has no deadline, want one visibility timeout after its start")
	} else if left := got.deadline.Sub(got.at); left <= 0 || left > 5*time.Minute {
		t.Errorf("the context of the handler ends %v after its start, want at most the visibility timeout of 5m", left)
	}
	checkState(t, "the handled job", readJob(t, e.db, id), "done", 1)
	checkWorkerLog(t, e.buf, "w-fields")
}

// AC-02-16: the context of a handler ends, with context.DeadlineExceeded, one
// visibility timeout of real time after the handler was called; the job of a
// handler that returns that error is queued again.
func TestWorkerHandlerContextEndsAfterTheVisibilityTimeout(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	bound := bounded(t)
	const timeout = 200 * time.Millisecond
	// The real clock, with backoffs of an hour so that the failed job is not
	// claimed a second time.
	q := queue.New(db, queue.Config{
		VisibilityTimeout: timeout,
		PollInterval:      50 * time.Millisecond,
		BaseBackoff:       time.Hour,
		MaxBackoff:        time.Hour,
	})
	type call struct {
		hasDeadline bool
		err         error
		waited      time.Duration
	}
	calls := make(chan call, 8)
	w := queue.NewWorker(q, "w-deadline", nil, "q1")
	w.Handle("test.slow", func(ctx context.Context, _ *queue.Job) error {
		started := time.Now()
		_, ok := ctx.Deadline()
		<-ctx.Done()
		calls <- call{hasDeadline: ok, err: ctx.Err(), waited: time.Since(started)}
		return ctx.Err()
	})
	id := enqueue(t, db, "test.slow", marked(1), queue.EnqueueOptions{Queue: "q1", RunAt: time.Now().Add(-time.Hour)})

	run := start(t, bound, w.Run)
	got := receive(bound, t, calls, "the end of the context of the handler")
	waitFor(bound, t, "the recording of the failure", func() bool { return readJob(t, db, id).State != "running" })
	run.stop(t)

	if !got.hasDeadline {
		t.Errorf("the context of the handler has no deadline")
	}
	if !errors.Is(got.err, context.DeadlineExceeded) {
		t.Errorf("the context of the handler ended with %v, want context.DeadlineExceeded", got.err)
	}
	if got.waited < timeout/2 || got.waited > 10*time.Second {
		t.Errorf("the context of the handler ended after %v, want it after the visibility timeout of %v", got.waited, timeout)
	}
	row := readJob(t, db, id)
	checkState(t, "the job whose handler ran out of time", row, "queued", 1)
	checkUnlocked(t, "the job whose handler ran out of time", row)
	checkLastError(t, "the job whose handler ran out of time", row, context.DeadlineExceeded.Error())
	if len(calls) != 0 {
		t.Errorf("the handler ran a second time, want the failed job to wait for its backoff")
	}
}

// AC-02-16: a job that a dead worker left running with an expired lock is
// swept by Run before its first claim and handled, with one more attempt.
func TestWorkerHandlesAJobLeftRunningBeforeRunStarted(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	id := enqueue(t, e.db, "test.recover", marked(1), due("q1"))
	if job := mustClaim(t, e.q, "w-dead", "q1"); job.ID != id {
		t.Fatalf("the dead worker claimed the job %v, want %v", job.ID, id)
	}
	setLockedAt(t, e.db, id, epoch.Add(-6*time.Minute))

	attempts := make(chan int, 8)
	w := queue.NewWorker(e.q, "w-alive", nil, "q1")
	w.Handle("test.recover", func(_ context.Context, job *queue.Job) error {
		attempts <- job.Attempts
		return nil
	})
	run := start(t, e.bound, w.Run)
	if got := receive(e.bound, t, attempts, "the handling of the abandoned job"); got != 2 {
		t.Errorf("the handler received the abandoned job with attempts %d, want 2", got)
	}
	waitFor(e.bound, t, "the completion of the abandoned job", func() bool { return readJob(t, e.db, id).State == "done" })
	run.stop(t)

	row := readJob(t, e.db, id)
	checkState(t, "the abandoned job", row, "done", 2)
	checkUnlocked(t, "the abandoned job", row)
}

// AC-02-16: a job whose lock expires while the worker is idle is swept after
// a Wait and handled, without anyone else calling Sweep; a job whose lock is
// recent is left to its worker.
func TestWorkerSweepsWhileItRuns(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	attempts := make(chan int, 8)
	w := queue.NewWorker(e.q, "w-alive", nil, "q1")
	w.Handle("test.recover", func(_ context.Context, job *queue.Job) error {
		attempts <- job.Attempts
		return nil
	})
	// Not due for the worker, so that only the test can arrange its state.
	abandoned := enqueue(t, e.db, "test.recover", marked(1), queue.EnqueueOptions{Queue: "q1", RunAt: epoch.Add(time.Hour)})
	held := enqueue(t, e.db, "test.recover", marked(2), queue.EnqueueOptions{Queue: "q1", RunAt: epoch.Add(time.Hour)})

	run := start(t, e.bound, w.Run)
	arrange := func(id uuid.UUID, lockedAt time.Time) {
		t.Helper()
		_, err := e.db.ExecContext(e.bound,
			"UPDATE jobs SET state = 'running', attempts = 1, locked_by = 'w-dead', locked_at = $1, run_at = $2 WHERE id = $3",
			lockedAt, epoch.Add(-time.Second), id)
		if err != nil {
			t.Fatalf("arrange a job left running: %v", err)
		}
	}
	arrange(held, epoch.Add(-4*time.Minute))
	arrange(abandoned, epoch.Add(-6*time.Minute))

	if got := receive(e.bound, t, attempts, "the handling of the abandoned job"); got != 2 {
		t.Errorf("the handler received the abandoned job with attempts %d, want 2", got)
	}
	waitFor(e.bound, t, "the completion of the abandoned job", func() bool { return readJob(t, e.db, abandoned).State == "done" })
	run.stop(t)

	checkState(t, "the abandoned job", readJob(t, e.db, abandoned), "done", 2)
	row := readJob(t, e.db, held)
	checkState(t, "the job whose lock is recent", row, "running", 1)
	checkLocked(t, "the job whose lock is recent", row, "w-dead", epoch.Add(-4*time.Minute))
	if len(attempts) != 0 {
		t.Errorf("the handler ran for a job whose lock had not expired")
	}
}

// AC-02-17: Run returns ErrInvalidArgument at once for a worker whose id is
// empty, and claims nothing.
func TestWorkerRunRejectsAnEmptyID(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	id := enqueue(t, e.db, "test.ok", marked(1), due("q1"))

	var calls atomic.Int32
	w := queue.NewWorker(e.q, "", nil)
	w.Handle("test.ok", func(context.Context, *queue.Job) error {
		calls.Add(1)
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- w.Run(e.bound) }()
	err := receive(e.bound, t, done, "the return of Run")
	if !errors.Is(err, queue.ErrInvalidArgument) {
		t.Errorf("Run of a worker without an id returned %v, want an error that is queue.ErrInvalidArgument", err)
	}
	if e.bound.Err() != nil {
		t.Errorf("Run of a worker without an id returned only when the bound of the test ended, want at once")
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("the handler ran %d times, want 0", got)
	}
	row := readJob(t, e.db, id)
	checkState(t, "the job", row, "queued", 0)
	checkUnlocked(t, "the job", row)
}

// AC-02-17: Handle with a kind that has a handler replaces it.
func TestWorkerHandleReplacesAnEarlierHandler(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	var first atomic.Int32
	second := make(chan uuid.UUID, 8)
	w := queue.NewWorker(e.q, "w-replace", nil, "q1")
	w.Handle("test.ok", func(context.Context, *queue.Job) error {
		first.Add(1)
		return errBoom
	})
	w.Handle("test.ok", func(_ context.Context, job *queue.Job) error {
		second <- job.ID
		return nil
	})
	id := enqueue(t, e.db, "test.ok", marked(1), due("q1"))

	run := start(t, e.bound, w.Run)
	if got := receive(e.bound, t, second, "the call of the second handler"); got != id {
		t.Errorf("the second handler received the job %v, want %v", got, id)
	}
	waitFor(e.bound, t, "the completion of the job", func() bool { return readJob(t, e.db, id).State == "done" })
	run.stop(t)
	if got := first.Load(); got != 0 {
		t.Errorf("the replaced handler ran %d times, want 0", got)
	}
}

// record is one log record as recordingHandler keeps it.
type record struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

// logState is what the handlers derived from one recordingHandler share.
type logState struct {
	mu      sync.Mutex
	records []record
	errors  chan struct{} // one value per record at level ERROR or above
}

// recordingHandler is the slog.Handler of the test of a closed pool: it keeps
// every record with the attributes of the logger and signals each record at
// level ERROR.
type recordingHandler struct {
	state *logState
	attrs []slog.Attr
}

func newRecordingHandler() *recordingHandler {
	return &recordingHandler{state: &logState{errors: make(chan struct{}, 4096)}}
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	rec := record{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	for _, a := range h.attrs {
		rec.attrs[a.Key] = a.Value.Resolve().String()
	}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.Resolve().String()
		return true
	})
	h.state.mu.Lock()
	h.state.records = append(h.state.records, rec)
	h.state.mu.Unlock()
	if r.Level >= slog.LevelError {
		select {
		case h.state.errors <- struct{}{}:
		default:
		}
	}
	return nil
}

func (h *recordingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &recordingHandler{state: h.state, attrs: append(slices.Clone(h.attrs), attrs...)}
}

func (h *recordingHandler) WithGroup(string) slog.Handler { return h }

func (h *recordingHandler) all() []record {
	h.state.mu.Lock()
	defer h.state.mu.Unlock()
	return slices.Clone(h.state.records)
}

// AC-02-17: on a pool that is closed, Run logs at level ERROR, keeps running
// and trying, and returns nil when its context is cancelled. Every record
// carries the worker id.
func TestWorkerKeepsRunningWhenTheDatabaseFails(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	bound := bounded(t)
	id := enqueue(t, db, "test.ok", marked(1), queue.EnqueueOptions{Queue: "q1", RunAt: time.Now().Add(-time.Hour)})

	closed := openOn(t, db, store.Options{}, false)
	if err := closed.Close(); err != nil {
		t.Fatalf("close the second pool: %v", err)
	}
	q := queue.New(closed, queue.Config{PollInterval: 50 * time.Millisecond})
	h := newRecordingHandler()
	var calls atomic.Int32
	w := queue.NewWorker(q, "w-closed", slog.New(h), "q1")
	w.Handle("test.ok", func(context.Context, *queue.Job) error {
		calls.Add(1)
		return nil
	})

	run := start(t, bound, w.Run)
	// Several records: after a failure the worker pauses and tries again.
	for i := range 3 {
		receive(bound, t, h.state.errors, fmt.Sprintf("log record %d at level ERROR", i+1))
	}
	if run.returned() {
		t.Fatalf("Run returned %v on a closed pool, want it to keep running until its context is cancelled", run.join())
	}
	run.stop(t)

	records := h.all()
	errorsLogged := 0
	for _, rec := range records {
		if rec.attrs["worker"] != "w-closed" {
			t.Errorf("the record %q at level %v has the attribute worker %q, want w-closed", rec.msg, rec.level, rec.attrs["worker"])
		}
		if rec.level >= slog.LevelError {
			errorsLogged++
		}
	}
	if errorsLogged < 3 {
		t.Errorf("the worker logged %d records at level ERROR, want at least 3", errorsLogged)
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("the handler ran %d times on a closed pool, want 0", got)
	}
	checkState(t, "the job", readJob(t, db, id), "queued", 0)
}

// AC-02-17: when Complete finds that its job is no longer running, because it
// was taken from the worker while its handler ran, the worker logs at level
// WARN, not ERROR, and goes on to the next job.
func TestWorkerLogsALostJobAtLevelWarnAndKeepsRunning(t *testing.T) {
	t.Parallel()
	e := newWorkerEnv(t)
	h := newRecordingHandler()
	next := make(chan uuid.UUID, 8)
	w := queue.NewWorker(e.q, "w-lost", slog.New(h), "q1")
	w.Handle("test.lost", func(ctx context.Context, job *queue.Job) error {
		// Someone else finishes the job while its handler runs.
		return e.q.Complete(ctx, job.ID)
	})
	w.Handle("test.ok", func(_ context.Context, job *queue.Job) error {
		next <- job.ID
		return nil
	})
	lost := enqueue(t, e.db, "test.lost", marked(1), queue.EnqueueOptions{Queue: "q1", Priority: 9, RunAt: epoch})
	after := enqueue(t, e.db, "test.ok", marked(2), queue.EnqueueOptions{Queue: "q1", Priority: 1, RunAt: epoch})

	run := start(t, e.bound, w.Run)
	if got := receive(e.bound, t, next, "the handling of the next job"); got != after {
		t.Errorf("the handler of test.ok received the job %v, want %v", got, after)
	}
	waitFor(e.bound, t, "the completion of the next job", func() bool { return readJob(t, e.db, after).State == "done" })
	run.stop(t)

	checkState(t, "the job that was finished by someone else", readJob(t, e.db, lost), "done", 1)
	warned := false
	for _, rec := range h.all() {
		if rec.attrs["worker"] != "w-lost" {
			t.Errorf("the record %q has the attribute worker %q, want w-lost", rec.msg, rec.attrs["worker"])
		}
		if rec.level >= slog.LevelError {
			t.Errorf("the worker logged %q at level %v, want a job that is no longer running logged at level WARN", rec.msg, rec.level)
		}
		if rec.level == slog.LevelWarn {
			warned = true
		}
	}
	if !warned {
		t.Errorf("the worker logged no record at level WARN for the job that was no longer running")
	}
}
