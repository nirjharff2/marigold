package queue

import (
	"context"
	"errors"
	"log/slog"
)

// ErrPermanent marks a failure that must not be retried. Fail marks the job dead
// at once when its cause wraps ErrPermanent.
var ErrPermanent = errors.New("queue: permanent failure")

// ErrUnknownKind is the failure of a job whose kind has no handler. The worker
// fails such a job with a cause that wraps ErrPermanent and ErrUnknownKind.
var ErrUnknownKind = errors.New("queue: no handler for this kind")

// Handler processes one job. A nil result completes the job; an error fails it,
// permanently when the error wraps ErrPermanent. ctx is not cancelled when the
// worker is asked to stop; it ends VisibilityTimeout after the handler started.
type Handler func(ctx context.Context, job *Job) error

// Worker claims jobs of its queues one at a time and runs the handler of their
// kind. Obtain one from NewWorker, register handlers with Handle, then call Run.
type Worker struct{}

// NewWorker returns a worker named id that claims from the given queues of q, or
// from every queue when none is given, and logs to log. A nil log discards. It
// performs no I/O.
func NewWorker(q *Queue, id string, log *slog.Logger, queues ...string) *Worker {
	panic("harness:stub phase-02")
}

// Handle registers h as the handler of jobs of that kind, replacing an earlier
// one. It is called before Run.
func (w *Worker) Handle(kind string, h Handler) {
	panic("harness:stub phase-02")
}

// Run loops claim → handler → complete or fail, sweeps periodically and waits
// with Queue.Wait when nothing is due. A panicking handler fails its job, a job
// of an unknown kind is failed permanently, and a database error is logged and
// retried. When ctx is cancelled Run stops claiming, lets the running handler
// finish and records its outcome, and returns nil. It is ErrInvalidArgument, at
// once, for a worker whose id is empty.
func (w *Worker) Run(ctx context.Context) error {
	panic("harness:stub phase-02")
}
