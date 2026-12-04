package queue_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// testBound limits every call that would hang on a wrong implementation.
const testBound = 30 * time.Second

// pollEvery is the period of the bounded polls of this package: where the only
// signal is a row another goroutine writes, the row is read on a ticker.
const pollEvery = 20 * time.Millisecond

// errBoom is the error a handler or a publisher of a test fails with.
var errBoom = errors.New("queue_test: boom")

// epoch is the instant T of the fixed clock: a whole second.
var epoch = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

// payloadMarker is a text that test payloads hold and no log line may hold.
const payloadMarker = "zz-payload-7f3a"

// bounded returns a context that ends with the test and at the latest after
// testBound.
func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testBound)
	t.Cleanup(cancel)
	return ctx
}

// clock is the clock a test owns and a Queue reads through Config.Now.
type clock struct{ at atomic.Pointer[time.Time] }

func newClock(at time.Time) *clock {
	c := &clock{}
	c.Set(at)
	return c
}

func (c *clock) Now() time.Time { return *c.at.Load() }

func (c *clock) Set(at time.Time) { c.at.Store(&at) }

// zeroJitter is the Config.Jitter of the tests: with it Backoff is exactly
// half the nominal delay.
func zeroJitter() float64 { return 0 }

// fixedConfig returns the configuration of the tests with a fixed clock:
// visibility timeout 5m, backoff from 2s to 5m without jitter, and a short
// poll interval for the worker tests.
func fixedConfig(c *clock) queue.Config {
	return queue.Config{
		VisibilityTimeout: 5 * time.Minute,
		PollInterval:      50 * time.Millisecond,
		BaseBackoff:       2 * time.Second,
		MaxBackoff:        5 * time.Minute,
		Now:               c.Now,
		Jitter:            zeroJitter,
	}
}

// schemaOf returns the private schema of a pool that storetest made.
func schemaOf(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read the current schema: %v", err)
	}
	if schema == "" {
		t.Fatal("the current schema is empty")
	}
	return schema
}

// openOn opens a second pool with store.Open on the private schema of db. The
// caller closes it, or passes closeAtEnd to have the test do it.
func openOn(t *testing.T, db *sql.DB, o store.Options, closeAtEnd bool) *sql.DB {
	t.Helper()
	o.SearchPath = schemaOf(t, db) + ",public"
	pool, err := store.Open(t.Context(), storetest.DSN(t), o)
	if err != nil {
		t.Fatalf("store.Open on the private schema: %v", err)
	}
	if closeAtEnd {
		t.Cleanup(func() {
			if err := pool.Close(); err != nil {
				t.Errorf("close the second pool: %v", err)
			}
		})
	}
	return pool
}

// countRows returns the result of a count(*) statement.
func countRows(t *testing.T, q store.DBTX, statement string, args ...any) int {
	t.Helper()
	var n int
	if err := q.QueryRowContext(t.Context(), statement, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return n
}

// enqueue calls queue.Enqueue and fails the test when it fails.
func enqueue(t *testing.T, q store.DBTX, kind string, payload any, o queue.EnqueueOptions) uuid.UUID {
	t.Helper()
	id, err := queue.Enqueue(t.Context(), q, kind, payload, o)
	if err != nil {
		t.Fatalf("Enqueue(%q, %+v) returned the error %v, want nil", kind, o, err)
	}
	if id == (uuid.UUID{}) {
		t.Fatalf("Enqueue(%q, %+v) returned the zero id and a nil error", kind, o)
	}
	return id
}

// due returns the options of a job on queueName that is due at the epoch.
func due(queueName string) queue.EnqueueOptions {
	return queue.EnqueueOptions{Queue: queueName, RunAt: epoch}
}

// claim calls Claim and fails the test when it returns an error. The job may
// be nil.
func claim(t *testing.T, q *queue.Queue, workerID string, queues ...string) *queue.Job {
	t.Helper()
	job, err := q.Claim(t.Context(), workerID, queues...)
	if err != nil {
		t.Fatalf("Claim(%q, %q) returned the error %v, want nil", workerID, queues, err)
	}
	return job
}

// mustClaim calls Claim and fails the test when it returns no job.
func mustClaim(t *testing.T, q *queue.Queue, workerID string, queues ...string) *queue.Job {
	t.Helper()
	job := claim(t, q, workerID, queues...)
	if job == nil {
		t.Fatalf("Claim(%q, %q) returned nil, nil, want a job", workerID, queues)
	}
	return job
}

// checkNoClaim asserts that Claim returns nil, nil.
func checkNoClaim(t *testing.T, q *queue.Queue, workerID string, queues ...string) {
	t.Helper()
	if job := claim(t, q, workerID, queues...); job != nil {
		t.Errorf("Claim(%q, %q) returned the job %v of kind %q, want nil, nil", workerID, queues, job.ID, job.Kind)
	}
}

// jobRow is a row of jobs as the tests read it.
type jobRow struct {
	Kind        string
	Queue       string
	Payload     string
	DedupeKey   sql.Null[string]
	State       string
	Priority    int
	RunAt       time.Time
	Attempts    int
	MaxAttempts int
	LockedBy    sql.Null[string]
	LockedAt    sql.Null[time.Time]
	LastError   sql.Null[string]
	CreatedAt   time.Time
	FinishedAt  sql.Null[time.Time]
}

// readJob reads the row of the job id and fails the test when there is none.
func readJob(t *testing.T, q store.DBTX, id uuid.UUID) jobRow {
	t.Helper()
	var r jobRow
	err := q.QueryRowContext(t.Context(),
		`SELECT kind, queue, payload::text, dedupe_key, state, priority, run_at, attempts, max_attempts,
       locked_by, locked_at, last_error, created_at, finished_at
FROM jobs WHERE id = $1`, id).Scan(
		&r.Kind, &r.Queue, &r.Payload, &r.DedupeKey, &r.State, &r.Priority, &r.RunAt, &r.Attempts, &r.MaxAttempts,
		&r.LockedBy, &r.LockedAt, &r.LastError, &r.CreatedAt, &r.FinishedAt)
	if err != nil {
		t.Fatalf("read the job %v: %v", id, err)
	}
	return r
}

func sameNullTime(a, b sql.Null[time.Time]) bool {
	return a.Valid == b.Valid && (!a.Valid || a.V.Equal(b.V))
}

// same reports whether two readings of a row hold the same values.
func (r jobRow) same(o jobRow) bool {
	return r.Kind == o.Kind && r.Queue == o.Queue && r.Payload == o.Payload && r.DedupeKey == o.DedupeKey &&
		r.State == o.State && r.Priority == o.Priority && r.RunAt.Equal(o.RunAt) && r.Attempts == o.Attempts &&
		r.MaxAttempts == o.MaxAttempts && r.LockedBy == o.LockedBy && sameNullTime(r.LockedAt, o.LockedAt) &&
		r.LastError == o.LastError && r.CreatedAt.Equal(o.CreatedAt) && sameNullTime(r.FinishedAt, o.FinishedAt)
}

// checkState asserts the state and the attempt count of a row.
func checkState(t *testing.T, what string, r jobRow, state string, attempts int) {
	t.Helper()
	if r.State != state || r.Attempts != attempts {
		t.Errorf("%s: the row has state %q and attempts %d, want %q and %d", what, r.State, r.Attempts, state, attempts)
	}
}

// checkUnlocked asserts that the lock columns of a row are NULL.
func checkUnlocked(t *testing.T, what string, r jobRow) {
	t.Helper()
	if r.LockedBy.Valid || r.LockedAt.Valid {
		t.Errorf("%s: the row has locked_by %+v and locked_at %+v, want both NULL", what, r.LockedBy, r.LockedAt)
	}
}

// checkLocked asserts that a row is locked by workerID at the instant at.
func checkLocked(t *testing.T, what string, r jobRow, workerID string, at time.Time) {
	t.Helper()
	if !r.LockedBy.Valid || r.LockedBy.V != workerID {
		t.Errorf("%s: locked_by is %+v, want %q", what, r.LockedBy, workerID)
	}
	if !r.LockedAt.Valid || !r.LockedAt.V.Equal(at) {
		t.Errorf("%s: locked_at is %+v, want %v", what, r.LockedAt, at)
	}
}

// checkLastError asserts the last_error of a row.
func checkLastError(t *testing.T, what string, r jobRow, want string) {
	t.Helper()
	if !r.LastError.Valid || r.LastError.V != want {
		t.Errorf("%s: last_error is %+v, want %q", what, r.LastError, want)
	}
}

// checkTime asserts that a nullable instant of a row is set to want.
func checkTime(t *testing.T, what string, got sql.Null[time.Time], want time.Time) {
	t.Helper()
	if !got.Valid || !got.V.Equal(want) {
		t.Errorf("%s is %+v, want %v", what, got, want)
	}
}

// setLockedAt arranges the age of the lock of a running job.
func setLockedAt(t *testing.T, db *sql.DB, id uuid.UUID, at time.Time) {
	t.Helper()
	res, err := db.ExecContext(t.Context(), "UPDATE jobs SET locked_at = $1 WHERE id = $2 AND state = 'running'", at, id)
	if err != nil {
		t.Fatalf("set locked_at of the job %v: %v", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("set locked_at of the job %v: %d rows changed (%v), want 1: the job is not running", id, n, err)
	}
}

// decodeJSON decodes one JSON value. Duplicate names are accepted, because the
// lines of a log may hold them.
func decodeJSON(t *testing.T, text []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(text, &v, jsontext.AllowDuplicateNames(true)); err != nil {
		t.Fatalf("%q is not one JSON value: %v", text, err)
	}
	return v
}

// checkJSON asserts that got and want are the same JSON value. The bytes read
// back from a jsonb column differ from those written, so both are decoded.
func checkJSON(t *testing.T, what string, got []byte, want string) {
	t.Helper()
	if g, w := decodeJSON(t, got), decodeJSON(t, []byte(want)); !reflect.DeepEqual(g, w) {
		t.Errorf("%s is the JSON value %s, want %s", what, got, want)
	}
}

// receive waits for a value of ch under the bound of the test.
func receive[T any](ctx context.Context, t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("%s did not happen within the bound of the test", what)
		panic("unreachable")
	}
}

// waitFor reads a condition on a ticker until it holds. It is the bounded poll
// for a row that another goroutine writes.
func waitFor(ctx context.Context, t *testing.T, what string, cond func() bool) {
	t.Helper()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("%s did not happen within the bound of the test", what)
		}
	}
}

// running is a Worker.Run or a Relay.Run in a goroutine of the test.
type running struct {
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error
}

// start calls run in a goroutine with a context the test can cancel. The
// goroutine is joined when the test ends, whatever happened.
func start(t *testing.T, parent context.Context, run func(ctx context.Context) error) *running {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		r.join()
	})
	return r
}

// errNoReturn is what join reports for a Run that does not return.
var errNoReturn = errors.New("queue_test: Run did not return after its context ended")

// join waits for the goroutine and returns what Run returned. The context of
// Run ends at the latest with the bound of the test, so a Run that has not
// returned a while after that never will.
func (r *running) join() error {
	r.once.Do(func() {
		timeout := time.NewTimer(testBound + 10*time.Second)
		defer timeout.Stop()
		select {
		case r.err = <-r.done:
		case <-timeout.C:
			r.err = errNoReturn
		}
	})
	return r.err
}

// returned reports whether Run has returned already.
func (r *running) returned() bool {
	select {
	case err := <-r.done:
		r.once.Do(func() { r.err = err })
		return true
	default:
		return false
	}
}

// stop cancels the context of Run, joins it and asserts that it returned nil.
func (r *running) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	if err := r.join(); err != nil {
		t.Errorf("Run returned the error %v after its context was cancelled, want nil", err)
	}
}

// logBuffer is the mutex-guarded buffer behind the JSON logger of a test.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// jsonLogger returns a logger that writes every record, DEBUG included, as one
// JSON line to the returned buffer.
func jsonLogger() (*slog.Logger, *logBuffer) {
	buf := &logBuffer{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// logLines decodes the lines of a JSON log.
func logLines(t *testing.T, buf *logBuffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.Lines(buf.String()) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m, ok := decodeJSON(t, []byte(line)).(map[string]any)
		if !ok {
			t.Fatalf("the log line %q is not a JSON object", line)
		}
		out = append(out, m)
	}
	return out
}

// checkWorkerLog asserts what holds for every record of a worker: it carries
// the attribute worker with the id, and no line holds a payload.
func checkWorkerLog(t *testing.T, buf *logBuffer, workerID string) []map[string]any {
	t.Helper()
	if text := buf.String(); strings.Contains(text, payloadMarker) {
		t.Errorf("the log of the worker holds %q, a part of a payload:\n%s", payloadMarker, text)
	}
	lines := logLines(t, buf)
	for _, line := range lines {
		if got, _ := line["worker"].(string); got != workerID {
			t.Errorf("the log record %v has the member worker %v, want %q", line, line["worker"], workerID)
		}
	}
	return lines
}

// checkFailureRecord asserts that the log holds exactly one record at level
// WARN for the failed job id, with the attributes job_id, kind, queue, attempt
// and error.
func checkFailureRecord(t *testing.T, lines []map[string]any, id uuid.UUID, kind, queueName string, attempt int) {
	t.Helper()
	var found []map[string]any
	for _, line := range lines {
		if got, _ := line["job_id"].(string); got == id.String() && line["level"] == "WARN" {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the log holds %d records at level WARN with job_id %v, want exactly one for the failed job; records: %v", len(found), id, lines)
	}
	rec := found[0]
	if rec["kind"] != kind || rec["queue"] != queueName {
		t.Errorf("the record of the failed job has kind %v and queue %v, want %q and %q", rec["kind"], rec["queue"], kind, queueName)
	}
	if got, ok := rec["attempt"].(float64); !ok || int(got) != attempt {
		t.Errorf("the record of the failed job has attempt %v, want %d", rec["attempt"], attempt)
	}
	if _, ok := rec["error"]; !ok {
		t.Errorf("the record of the failed job has no member error: %v", rec)
	}
}

// event is one call of a Publisher.
type event struct {
	topic   string
	payload []byte
	at      time.Time
}

// recorder is the recording publisher of the outbox tests. It appends every
// call under its mutex, in the order of the calls, and fails for failTopic
// with failErr: for ever when failures is negative, otherwise that many times.
type recorder struct {
	mu        sync.Mutex
	events    []event
	failTopic string
	failErr   error
	failures  int
	seen      chan event // when not nil, every call is also sent here
}

func (r *recorder) Publish(_ context.Context, topic string, payload []byte) error {
	ev := event{topic: topic, payload: slices.Clone(payload), at: time.Now()}
	r.mu.Lock()
	r.events = append(r.events, ev)
	var err error
	if r.failErr != nil && topic == r.failTopic && r.failures != 0 {
		if r.failures > 0 {
			r.failures--
		}
		err = r.failErr
	}
	r.mu.Unlock()
	if r.seen != nil {
		r.seen <- ev
	}
	return err
}

// failFor makes the recorder fail for topic with err, n times or for ever when
// n is negative. A nil err clears the failure.
func (r *recorder) failFor(topic string, err error, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failTopic, r.failErr, r.failures = topic, err, n
}

// calls returns the calls made so far.
func (r *recorder) calls() []event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// topics returns the topics of the calls made so far, in order.
func (r *recorder) topics() []string {
	var out []string
	for _, ev := range r.calls() {
		out = append(out, ev.topic)
	}
	return out
}

// publish commits one outbox row.
func publish(t *testing.T, db *sql.DB, topic string, payload any) {
	t.Helper()
	if err := queue.Publish(t.Context(), db, topic, payload); err != nil {
		t.Fatalf("Publish(%q) returned the error %v, want nil", topic, err)
	}
}

// outboxRow is a row of outbox as the tests read it.
type outboxRow struct {
	Topic     string
	Payload   string
	Published bool
}

// outboxRows returns the rows of outbox in ascending order of id.
func outboxRows(t *testing.T, db *sql.DB) []outboxRow {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT topic, payload::text, published_at IS NOT NULL FROM outbox ORDER BY id")
	if err != nil {
		t.Fatalf("read the outbox: %v", err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.Topic, &r.Payload, &r.Published); err != nil {
			t.Fatalf("scan an outbox row: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the outbox: %v", err)
	}
	return out
}
