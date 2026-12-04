// Package queue is Marigold's job queue and transactional outbox, both in
// PostgreSQL: jobs are claimed with FOR UPDATE SKIP LOCKED, retried with backoff
// and swept after a visibility timeout, and outbox events are relayed at least
// once. A job or an event commits with the change that causes it.
package queue

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"time"
	"uuid"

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
	panic("harness:stub phase-02")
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
type Queue struct{}

// New returns a Queue on db with cfg, whose zero fields take their defaults. It
// performs no I/O.
func New(db *sql.DB, cfg Config) *Queue {
	panic("harness:stub phase-02")
}

// Claim takes the next due job of the given queues, or of every queue when none
// is given: the queued job with the highest priority and then the earliest
// run_at among those whose run_at is not after Config.Now(). It marks the job
// running, locked by workerID at Config.Now(), and counts the attempt. It returns
// nil, nil when no job is due. Two calls never return the same queued job.
func (q *Queue) Claim(ctx context.Context, workerID string, queues ...string) (*Job, error) {
	panic("harness:stub phase-02")
}

// Complete marks the running job id done and releases its lock. It is
// ErrNotRunning when id is not a running job.
func (q *Queue) Complete(ctx context.Context, id uuid.UUID) error {
	panic("harness:stub phase-02")
}

// Fail records the failure of the running job id. The job returns to queued with
// run_at = Config.Now() + Backoff(attempts, BaseBackoff, MaxBackoff, Jitter()),
// or becomes dead when its attempts have reached max_attempts or cause wraps
// ErrPermanent. last_error holds the text of cause, at most MaxErrorLen bytes. It
// is ErrNotRunning when id is not a running job.
func (q *Queue) Fail(ctx context.Context, id uuid.UUID, cause error) error {
	panic("harness:stub phase-02")
}

// Sweep releases every running job whose lock is older than VisibilityTimeout: it
// returns the job to queued with its attempts unchanged, or marks it dead with
// the text of ErrVisibilityTimeout when its attempts have reached max_attempts.
// It returns the number of jobs it released.
func (q *Queue) Sweep(ctx context.Context) (int, error) {
	panic("harness:stub phase-02")
}

// Wait blocks until a notification arrives on Channel, until PollInterval has
// elapsed, or until ctx ends. It returns nil in the first two cases and the error
// of ctx in the third. It uses one connection of the pool while it waits and
// listens on it only for the duration of the call.
func (q *Queue) Wait(ctx context.Context) error {
	panic("harness:stub phase-02")
}
