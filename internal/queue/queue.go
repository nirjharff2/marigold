// Package queue is Marigold's job queue and transactional outbox, both in
// PostgreSQL: jobs are claimed with FOR UPDATE SKIP LOCKED, retried with backoff
// and swept after a visibility timeout, and outbox events are relayed at least
// once. A job or an event commits with the change that causes it.
package queue

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/jackc/pgx/v5/stdlib"

	"marigold/internal/store"
)

// The values of the contract that callers and tests may use.
const (
	// Channel is the NOTIFY channel on which Enqueue announces a job. The
	// payload of a notification is the queue name of the job.
	Channel = "marigold_jobs"
	// DefaultQueue is the queue of a job enqueued with an empty EnqueueOptions.Queue.
	DefaultQueue = "default"
	// DefaultMaxAttempts is the max_attempts of a job enqueued with MaxAttempts 0.
	DefaultMaxAttempts = 5
	// MaxErrorLen is the greatest length in bytes of jobs.last_error.
	MaxErrorLen = 1024
	// MaxNameLen is the greatest length in bytes of a kind, a queue name and an
	// outbox topic.
	MaxNameLen = 64
)

// The defaults of Config.
const (
	defaultVisibilityTimeout = 5 * time.Minute
	defaultPollInterval      = 2 * time.Second
	defaultBaseBackoff       = 2 * time.Second
	defaultMaxBackoff        = 5 * time.Minute
)

// unlistenTimeout bounds the UNLISTEN that ends a Wait, which runs even after
// the context of the call has ended.
const unlistenTimeout = 5 * time.Second

// noCauseText is the last_error of a job failed with a nil cause.
const noCauseText = "queue: failed without a cause"

// The statements of the queue. The instant of a Queue call is always a
// parameter: a Queue reads time only through Config.Now.
const (
	// A NULL run_at is the database's now(). With a dedupe key that a job of
	// the kind carries, nothing is inserted and no row is returned; a job
	// whose transaction is still open is waited for.
	insertJob = `INSERT INTO jobs (id, kind, queue, payload, dedupe_key, priority, run_at, max_attempts)
VALUES ($1, $2, $3, $4::jsonb, $5, $6, COALESCE($7, now()), $8)
ON CONFLICT (kind, dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING
RETURNING id`
	selectJobByDedupeKey = `SELECT id FROM jobs WHERE kind = $1 AND dedupe_key = $2`
	notifyJob            = `SELECT pg_notify('` + Channel + `', $1)`

	claimJob = `WITH next AS (
  SELECT id
  FROM jobs
  WHERE state = 'queued' AND run_at <= $2 AND (cardinality($3::text[]) = 0 OR queue = ANY($3))
  ORDER BY priority DESC, run_at
  FOR UPDATE SKIP LOCKED
  LIMIT 1
)
UPDATE jobs j
SET state = 'running', locked_by = $1, locked_at = $2, attempts = j.attempts + 1
FROM next
WHERE j.id = next.id
RETURNING j.id, j.kind, j.queue, j.payload, j.attempts, j.max_attempts, j.priority, j.run_at`

	completeJob = `UPDATE jobs
SET state = 'done', finished_at = $2, locked_by = NULL, locked_at = NULL
WHERE id = $1 AND state = 'running'`

	lockRunningJob = `SELECT attempts, max_attempts FROM jobs WHERE id = $1 AND state = 'running' FOR UPDATE`
	requeueJob     = `UPDATE jobs
SET state = 'queued', run_at = $3, last_error = $2, locked_by = NULL, locked_at = NULL
WHERE id = $1`
	killJob = `UPDATE jobs
SET state = 'dead', last_error = $2, finished_at = $3, locked_by = NULL, locked_at = NULL
WHERE id = $1`

	// $1 is the instant, $2 the instant minus the visibility timeout, $3 the
	// last_error of a job that has no attempt left.
	sweepJobs = `UPDATE jobs
SET state = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'queued' END,
    last_error = CASE WHEN attempts >= max_attempts THEN $3::text ELSE last_error END,
    finished_at = CASE WHEN attempts >= max_attempts THEN $1::timestamptz ELSE finished_at END,
    locked_by = NULL,
    locked_at = NULL
WHERE state = 'running' AND locked_at < $2::timestamptz`

	listenJobs   = `LISTEN ` + Channel
	unlistenJobs = `UNLISTEN ` + Channel
)

// ErrInvalidArgument is the error of Enqueue, Publish, Claim and Worker.Run for
// an argument the contract rejects: an empty or over-long kind, queue or topic, a
// negative MaxAttempts, an empty worker id, a payload that cannot be encoded.
var ErrInvalidArgument = errors.New("queue: invalid argument")

// ErrNotRunning is the error of Complete and Fail for an id that is not the id of
// a job in the state running: an unknown id, or a job that is queued, done or dead.
var ErrNotRunning = errors.New("queue: job is not running")

// ErrVisibilityTimeout is the last_error text of a job that Sweep marked dead
// because its lock expired on its last attempt.
var ErrVisibilityTimeout = errors.New("queue: visibility timeout exceeded")

// errNotPgx reports a pool whose driver is not pgx: such a pool cannot listen.
var errNotPgx = errors.New("queue: the pool is not a pgx pool")

// Job is a claimed job, as Claim returns it and a Handler receives it.
type Job struct {
	ID          uuid.UUID
	Kind        string
	Queue       string
	Payload     jsontext.Value // the JSON value of jobs.payload, in PostgreSQL's jsonb text form
	Attempts    int            // how often the job has been claimed, this claim included: 1 on the first
	MaxAttempts int
	Priority    int
	RunAt       time.Time
}

// EnqueueOptions are the optional properties of a job. The zero value is a job on
// the queue "default", due now, with priority 0, five attempts and no dedupe key.
type EnqueueOptions struct {
	Queue       string    // default "default"; the product uses agent, render, ingest
	RunAt       time.Time // zero means now
	Priority    int       // higher runs first
	MaxAttempts int       // default 5
	DedupeKey   string    // a second enqueue with the same (kind, key) inserts nothing
}

// Enqueue inserts a job of the given kind in the state queued through q, so that
// it commits or rolls back with the caller's transaction, and announces it with
// pg_notify(Channel, queue), which PostgreSQL delivers at commit. It returns the
// id of the job, a new version 7 UUID.
//
// payload is encoded with encoding/json/v2 and json.Deterministic(true). With a
// DedupeKey that a job of the same kind already carries, in any state, Enqueue
// inserts nothing and returns the id of that job. An argument the contract
// rejects is ErrInvalidArgument, and nothing is written.
func Enqueue(ctx context.Context, q store.DBTX, kind string, payload any, o EnqueueOptions) (uuid.UUID, error) {
	if !validName(kind) {
		return uuid.Nil(), fmt.Errorf("%w: the kind must hold 1 to 64 bytes", ErrInvalidArgument)
	}
	queueName := o.Queue
	if queueName == "" {
		queueName = DefaultQueue
	}
	if !validName(queueName) {
		return uuid.Nil(), fmt.Errorf("%w: the queue must hold at most 64 bytes", ErrInvalidArgument)
	}
	if o.MaxAttempts < 0 {
		return uuid.Nil(), fmt.Errorf("%w: MaxAttempts is negative", ErrInvalidArgument)
	}
	maxAttempts := o.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = DefaultMaxAttempts
	}
	encoded, err := encodePayload(payload)
	if err != nil {
		return uuid.Nil(), err
	}
	var dedupeKey, runAt any // NULL when absent
	if o.DedupeKey != "" {
		dedupeKey = o.DedupeKey
	}
	if !o.RunAt.IsZero() {
		runAt = o.RunAt
	}

	var id uuid.UUID
	err = q.QueryRowContext(ctx, insertJob,
		uuid.NewV7(), kind, queueName, encoded, dedupeKey, o.Priority, runAt, maxAttempts).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		// A job of this kind carries the key: it is the job of this call.
		if err := q.QueryRowContext(ctx, selectJobByDedupeKey, kind, o.DedupeKey).Scan(&id); err != nil {
			return uuid.Nil(), fmt.Errorf("select the job of a dedupe key: %w", err)
		}
		return id, nil
	}
	if err != nil {
		return uuid.Nil(), fmt.Errorf("insert a job: %w", err)
	}
	if _, err := q.ExecContext(ctx, notifyJob, queueName); err != nil {
		return uuid.Nil(), fmt.Errorf("notify job %s: %w", id, err)
	}
	return id, nil
}

// validName reports whether name can be a kind, a queue or an outbox topic: 1 to
// MaxNameLen bytes.
func validName(name string) bool {
	return name != "" && len(name) <= MaxNameLen
}

// encodePayload returns the JSON text of a job or outbox payload, or
// ErrInvalidArgument when it cannot be encoded.
func encodePayload(payload any) (string, error) {
	text, err := json.Marshal(payload, json.Deterministic(true))
	if err != nil {
		// The encoder's error can quote the value: it is not kept.
		return "", fmt.Errorf("%w: the payload cannot be encoded", ErrInvalidArgument)
	}
	return string(text), nil
}

// Config configures a Queue. A zero or negative duration and a nil function take
// the default.
type Config struct {
	VisibilityTimeout time.Duration    // default 5m
	PollInterval      time.Duration    // default 2s
	BaseBackoff       time.Duration    // default 2s
	MaxBackoff        time.Duration    // default 5m
	Now               func() time.Time // default time.Now
	Jitter            func() float64   // in [0, 1); default math/rand/v2
}

// Queue claims, completes, fails and sweeps the jobs of one database schema. It
// is safe for concurrent use. Obtain one from New.
type Queue struct {
	db  *sql.DB
	cfg Config // every field holds its value or its default
}

// New returns a Queue on db with cfg, whose zero fields take their defaults. It
// performs no I/O.
func New(db *sql.DB, cfg Config) *Queue {
	if cfg.VisibilityTimeout <= 0 {
		cfg.VisibilityTimeout = defaultVisibilityTimeout
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = defaultBaseBackoff
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = defaultMaxBackoff
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Jitter == nil {
		cfg.Jitter = rand.Float64
	}
	return &Queue{db: db, cfg: cfg}
}

// Claim takes the next due job of the given queues, or of every queue when none
// is given: the queued job with the highest priority and then the earliest
// run_at among those whose run_at is not after Config.Now(). It marks the job
// running, locked by workerID at Config.Now(), and counts the attempt. It returns
// nil, nil when no job is due. Two calls never return the same queued job.
func (q *Queue) Claim(ctx context.Context, workerID string, queues ...string) (*Job, error) {
	if workerID == "" {
		return nil, fmt.Errorf("%w: the worker id is empty", ErrInvalidArgument)
	}
	if queues == nil {
		// A nil slice would be a NULL array, which matches no queue.
		queues = []string{}
	}
	var (
		job     Job
		payload []byte
	)
	err := q.db.QueryRowContext(ctx, claimJob, workerID, q.cfg.Now(), queues).Scan(
		&job.ID, &job.Kind, &job.Queue, &payload, &job.Attempts, &job.MaxAttempts, &job.Priority, &job.RunAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim a job: %w", withContextErr(ctx, err))
	}
	job.Payload = jsontext.Value(payload)
	return &job, nil
}

// Complete marks the running job id done and releases its lock. It is
// ErrNotRunning when id is not a running job.
func (q *Queue) Complete(ctx context.Context, id uuid.UUID) error {
	res, err := q.db.ExecContext(ctx, completeJob, id, q.cfg.Now())
	if err != nil {
		return fmt.Errorf("complete job %s: %w", id, withContextErr(ctx, err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("complete job %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("complete job %s: %w", id, ErrNotRunning)
	}
	return nil
}

// Fail records the failure of the running job id. The job returns to queued with
// run_at = Config.Now() + Backoff(attempts, BaseBackoff, MaxBackoff, Jitter()),
// or becomes dead when its attempts have reached max_attempts or cause wraps
// ErrPermanent. last_error holds the text of cause, at most MaxErrorLen bytes. It
// is ErrNotRunning when id is not a running job.
func (q *Queue) Fail(ctx context.Context, id uuid.UUID, cause error) error {
	now := q.cfg.Now()
	text := errorText(cause)
	permanent := errors.Is(cause, ErrPermanent)
	// The row stays locked between reading its attempts and deciding its fate.
	err := store.InTx(ctx, q.db, func(tx *sql.Tx) error {
		var attempts, maxAttempts int
		err := tx.QueryRowContext(ctx, lockRunningJob, id).Scan(&attempts, &maxAttempts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotRunning
		}
		if err != nil {
			return err
		}
		if permanent || attempts >= maxAttempts {
			_, err = tx.ExecContext(ctx, killJob, id, text, now)
			return err
		}
		runAt := now.Add(Backoff(attempts, q.cfg.BaseBackoff, q.cfg.MaxBackoff, q.cfg.Jitter()))
		_, err = tx.ExecContext(ctx, requeueJob, id, text, runAt)
		return err
	})
	if err != nil {
		return fmt.Errorf("fail job %s: %w", id, withContextErr(ctx, err))
	}
	return nil
}

// errorText returns the last_error of a failure with cause: its text in valid
// UTF-8 without NUL bytes, which PostgreSQL cannot store, cut to the longest
// prefix of whole runes that is at most MaxErrorLen bytes.
func errorText(cause error) string {
	if cause == nil {
		return noCauseText
	}
	text := strings.ReplaceAll(strings.ToValidUTF8(cause.Error(), "�"), "\x00", "")
	if len(text) <= MaxErrorLen {
		return text
	}
	end := MaxErrorLen
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// Sweep releases every running job whose lock is older than VisibilityTimeout: it
// returns the job to queued with its attempts unchanged, or marks it dead with
// the text of ErrVisibilityTimeout when its attempts have reached max_attempts.
// It returns the number of jobs it released.
func (q *Queue) Sweep(ctx context.Context) (int, error) {
	now := q.cfg.Now()
	res, err := q.db.ExecContext(ctx, sweepJobs,
		now, now.Add(-q.cfg.VisibilityTimeout), ErrVisibilityTimeout.Error())
	if err != nil {
		return 0, fmt.Errorf("sweep the jobs: %w", withContextErr(ctx, err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sweep the jobs: %w", err)
	}
	return int(n), nil
}

// Wait blocks until a notification arrives on Channel, until PollInterval has
// elapsed, or until ctx ends. It returns nil in the first two cases and the error
// of ctx in the third. It uses one connection of the pool while it waits and
// listens on it only for the duration of the call.
func (q *Queue) Wait(ctx context.Context) error {
	// The poll interval counts from the call, not from the LISTEN.
	waitCtx, cancel := context.WithTimeout(ctx, q.cfg.PollInterval)
	defer cancel()

	conn, err := q.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("wait for a job: %w", withContextErr(ctx, err))
	}
	var waitErr error
	rawErr := conn.Raw(func(driverConn any) error {
		sc, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return errNotPgx
		}
		var clean bool
		clean, waitErr = listenOnce(ctx, waitCtx, sc)
		if !clean {
			// The pool discards the connection instead of taking it back.
			return driver.ErrBadConn
		}
		return nil
	})
	// Close gives the connection back to the pool. On one that Raw discarded
	// it only reports that the connection is gone already.
	_ = conn.Close()

	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("wait for a job: %w", ctx.Err())
	case waitErr != nil:
		return fmt.Errorf("wait for a job: %w", waitErr)
	case rawErr != nil && !errors.Is(rawErr, driver.ErrBadConn):
		return fmt.Errorf("wait for a job: %w", rawErr)
	}
	return nil
}

// listenOnce listens on Channel with the connection sc until a notification
// arrives or waitCtx ends, and stops listening before it returns. Its error is
// nil for a notification and for the deadline of waitCtx. clean reports whether
// the connection listens on nothing and holds no notification, so that it can go
// back to the pool; one that is not clean has been closed.
func listenOnce(ctx, waitCtx context.Context, sc *stdlib.Conn) (clean bool, err error) {
	c := sc.Conn()
	if _, listenErr := c.Exec(waitCtx, listenJobs); listenErr != nil {
		err = listenErr
	} else if n, waitErr := c.WaitForNotification(waitCtx); n == nil {
		err = waitErr
	}
	if err != nil && waitCtx.Err() != nil {
		// The poll interval elapsed, or ctx ended: Wait reports the latter.
		err = nil
	}

	// Stop listening on every path, also when ctx has ended.
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unlistenTimeout)
	defer cancel()
	if _, unlistenErr := c.Exec(cleanCtx, unlistenJobs); unlistenErr != nil {
		// A connection that does not close is dropped by the pool all the same.
		_ = c.Close(cleanCtx)
		return false, err
	}
	// Notifications that arrived after the first are buffered on the
	// connection. With a context that has ended, WaitForNotification hands
	// out what is buffered and reads nothing: they are dropped, so that a
	// later Wait on this connection does not return for them.
	ended, end := context.WithCancel(cleanCtx)
	end()
	for {
		if n, _ := c.WaitForNotification(ended); n == nil {
			break
		}
	}
	return true, err
}

// withContextErr returns err so that errors.Is finds the error of ctx in it when
// ctx has ended: a driver can report a call that its context interrupted with an
// error of its own.
func withContextErr(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		return fmt.Errorf("%w: %w", ctxErr, err)
	}
	return err
}
