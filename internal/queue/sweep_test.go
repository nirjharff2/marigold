package queue_test

import (
	"errors"
	"testing"
	"time"

	"marigold/internal/queue"
	"marigold/internal/store/storetest"
)

// AC-02-5: Sweep re-queues a running job whose lock is older than the
// visibility timeout and keeps its attempt count, run_at and last_error; a job
// locked exactly the timeout ago, or more recently, is left alone. The swept
// job is due at once and its next claim counts one more attempt.
func TestSweepRequeuesAJobWhoseLockExpired(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	expired := enqueue(t, db, "test.expired", nil, queue.EnqueueOptions{Queue: "q1", Priority: 3, RunAt: epoch.Add(-time.Minute)})
	atLimit := enqueue(t, db, "test.limit", nil, queue.EnqueueOptions{Queue: "q1", Priority: 2, RunAt: epoch})
	fresh := enqueue(t, db, "test.fresh", nil, queue.EnqueueOptions{Queue: "q1", Priority: 1, RunAt: epoch})
	queued := enqueue(t, db, "test.queued", nil, queue.EnqueueOptions{Queue: "q-idle", RunAt: epoch})
	for i, want := range []string{"test.expired", "test.limit", "test.fresh"} {
		if job := mustClaim(t, q, "w1", "q1"); job.Kind != want {
			t.Fatalf("claim %d returned the job of kind %q, want %q", i+1, job.Kind, want)
		}
	}
	setLockedAt(t, db, expired, epoch.Add(-5*time.Minute-time.Second))
	setLockedAt(t, db, atLimit, epoch.Add(-5*time.Minute))

	if n, err := q.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("Sweep returned %d, %v, want 1, nil", n, err)
	}

	row := readJob(t, db, expired)
	checkState(t, "the job whose lock expired", row, "queued", 1)
	checkUnlocked(t, "the job whose lock expired", row)
	if !row.RunAt.Equal(epoch.Add(-time.Minute)) {
		t.Errorf("run_at of the swept job is %v, want it unchanged, %v", row.RunAt, epoch.Add(-time.Minute))
	}
	if row.LastError.Valid || row.FinishedAt.Valid {
		t.Errorf("the swept job has last_error %+v and finished_at %+v, want both NULL as before", row.LastError, row.FinishedAt)
	}

	row = readJob(t, db, atLimit)
	checkState(t, "the job locked exactly the timeout ago", row, "running", 1)
	checkLocked(t, "the job locked exactly the timeout ago", row, "w1", epoch.Add(-5*time.Minute))
	row = readJob(t, db, fresh)
	checkState(t, "the job locked just now", row, "running", 1)
	checkLocked(t, "the job locked just now", row, "w1", epoch)
	checkState(t, "the job that is queued", readJob(t, db, queued), "queued", 0)

	if n, err := q.Sweep(ctx); err != nil || n != 0 {
		t.Errorf("a second Sweep returned %d, %v, want 0, nil", n, err)
	}

	job := mustClaim(t, q, "w2", "q1")
	if job.ID != expired || job.Attempts != 2 {
		t.Errorf("Claim after the sweep returned the job of kind %q with attempts %d, want the swept job with attempts 2", job.Kind, job.Attempts)
	}
	row = readJob(t, db, expired)
	checkState(t, "the swept job, claimed again", row, "running", 2)
	checkLocked(t, "the swept job, claimed again", row, "w2", epoch)
	checkNoClaim(t, q, "w2", "q1")
}

// AC-02-5: Sweep leaves every job that is not running alone, however old its
// lock columns would be, and returns 0 with a nil error when there is nothing
// to release; a swept job keeps the last_error of its earlier failure.
func TestSweepLeavesJobsThatAreNotRunningAlone(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	if n, err := q.Sweep(ctx); err != nil || n != 0 {
		t.Errorf("Sweep on an empty table returned %d, %v, want 0, nil", n, err)
	}

	queued := enqueue(t, db, "test.queued", nil, due("q-queued"))
	done := enqueue(t, db, "test.done", nil, due("q-done"))
	mustClaim(t, q, "w1", "q-done")
	if err := q.Complete(ctx, done); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	retried := enqueue(t, db, "test.retried", nil, due("q-retried"))
	mustClaim(t, q, "w1", "q-retried")
	if err := q.Fail(ctx, retried, errBoom); err != nil {
		t.Fatalf("Fail: %v", err)
	}

	clk.Set(epoch.Add(24 * time.Hour))
	if n, err := q.Sweep(ctx); err != nil || n != 0 {
		t.Errorf("Sweep without a running job returned %d, %v, want 0, nil", n, err)
	}
	checkState(t, "the queued job", readJob(t, db, queued), "queued", 0)
	checkState(t, "the done job", readJob(t, db, done), "done", 1)
	checkState(t, "the failed job", readJob(t, db, retried), "queued", 1)

	// The failed job is claimed again and its worker dies: the sweep keeps
	// the text of the earlier failure.
	mustClaim(t, q, "w1", "q-retried")
	clk.Set(epoch.Add(25 * time.Hour))
	if n, err := q.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("Sweep of the abandoned job returned %d, %v, want 1, nil", n, err)
	}
	row := readJob(t, db, retried)
	checkState(t, "the abandoned job", row, "queued", 2)
	checkUnlocked(t, "the abandoned job", row)
	checkLastError(t, "the abandoned job", row, errBoom.Error())
}

// AC-02-15: Sweep marks a job dead, with the text of ErrVisibilityTimeout,
// when its lock expired and its attempts have reached max_attempts, and counts
// it in its result together with the jobs it re-queued.
func TestSweepKillsAJobWhoseLockExpiredOnItsLastAttempt(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	clk := newClock(epoch)
	q := queue.New(db, fixedConfig(clk))

	if got := queue.ErrVisibilityTimeout.Error(); got != "queue: visibility timeout exceeded" {
		t.Fatalf("queue.ErrVisibilityTimeout has the text %q, want %q", got, "queue: visibility timeout exceeded")
	}

	once := enqueue(t, db, "test.once", nil, queue.EnqueueOptions{Queue: "q-once", RunAt: epoch, MaxAttempts: 1})
	twice := enqueue(t, db, "test.twice", nil, queue.EnqueueOptions{Queue: "q-twice", RunAt: epoch, MaxAttempts: 2})
	mustClaim(t, q, "w1", "q-once")
	mustClaim(t, q, "w1", "q-twice")
	setLockedAt(t, db, once, epoch.Add(-6*time.Minute))
	setLockedAt(t, db, twice, epoch.Add(-6*time.Minute))

	if n, err := q.Sweep(ctx); err != nil || n != 2 {
		t.Fatalf("Sweep returned %d, %v, want 2, nil", n, err)
	}
	row := readJob(t, db, once)
	checkState(t, "the job with one attempt", row, "dead", 1)
	checkUnlocked(t, "the job with one attempt", row)
	checkLastError(t, "the job with one attempt", row, queue.ErrVisibilityTimeout.Error())
	checkTime(t, "finished_at of the dead job", row.FinishedAt, epoch)

	row = readJob(t, db, twice)
	checkState(t, "the job with two attempts", row, "queued", 1)
	checkUnlocked(t, "the job with two attempts", row)
	if row.FinishedAt.Valid {
		t.Errorf("the re-queued job has finished_at %v, want NULL", row.FinishedAt.V)
	}

	checkNoClaim(t, q, "w1", "q-once")
	if job := mustClaim(t, q, "w1", "q-twice"); job.ID != twice || job.Attempts != 2 {
		t.Fatalf("Claim returned the job of kind %q with attempts %d, want the re-queued job with attempts 2", job.Kind, job.Attempts)
	}
	clk.Set(epoch.Add(time.Hour))
	setLockedAt(t, db, twice, epoch.Add(time.Hour-6*time.Minute))
	if n, err := q.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("the second Sweep returned %d, %v, want 1, nil", n, err)
	}
	row = readJob(t, db, twice)
	checkState(t, "the job with two attempts, swept twice", row, "dead", 2)
	checkUnlocked(t, "the job with two attempts, swept twice", row)
	checkLastError(t, "the job with two attempts, swept twice", row, "queue: visibility timeout exceeded")
	checkTime(t, "finished_at of the second dead job", row.FinishedAt, epoch.Add(time.Hour))

	if n, err := q.Sweep(ctx); err != nil || n != 0 {
		t.Errorf("a Sweep with nothing left returned %d, %v, want 0, nil", n, err)
	}
	clk.Set(epoch.Add(48 * time.Hour))
	checkNoClaim(t, q, "w1")
	if err := q.Complete(ctx, once); !errors.Is(err, queue.ErrNotRunning) {
		t.Errorf("Complete of the job that Sweep marked dead returned %v, want an error that is queue.ErrNotRunning", err)
	}
	checkState(t, "the dead job after Complete", readJob(t, db, once), "dead", 1)
}
