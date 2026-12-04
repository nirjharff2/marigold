package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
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
type Worker struct {
	q        *Queue
	id       string
	log      *slog.Logger // carries the attribute worker
	queues   []string
	handlers map[string]Handler
}

// NewWorker returns a worker named id that claims from the given queues of q, or
// from every queue when none is given, and logs to log. A nil log discards. It
// performs no I/O.
func NewWorker(q *Queue, id string, log *slog.Logger, queues ...string) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Worker{
		q:        q,
		id:       id,
		log:      log.With("worker", id),
		queues:   append([]string{}, queues...),
		handlers: make(map[string]Handler),
	}
}

// Handle registers h as the handler of jobs of that kind, replacing an earlier
// one. It is called before Run.
func (w *Worker) Handle(kind string, h Handler) {
	w.handlers[kind] = h
}

// Run loops claim → handler → complete or fail, sweeps periodically and waits
// with Queue.Wait when nothing is due. A panicking handler fails its job, a job
// of an unknown kind is failed permanently, and a database error is logged and
// retried. When ctx is cancelled Run stops claiming, lets the running handler
// finish and records its outcome, and returns nil. It is ErrInvalidArgument, at
// once, for a worker whose id is empty.
func (w *Worker) Run(ctx context.Context) error {
	if w.id == "" {
		return fmt.Errorf("%w: the worker id is empty", ErrInvalidArgument)
	}
	cfg := w.q.cfg
	lastSweep := w.sweep(ctx)
	for ctx.Err() == nil {
		if !cfg.Now().Before(lastSweep.Add(cfg.VisibilityTimeout)) {
			lastSweep = w.sweep(ctx)
		}
		job, err := w.q.Claim(ctx, w.id, w.queues...)
		if err != nil {
			w.retryAfter(ctx, "claiming a job failed", err)
			continue
		}
		if job != nil {
			w.process(ctx, job)
			continue
		}
		if err := w.q.Wait(ctx); err != nil {
			w.retryAfter(ctx, "waiting for a job failed", err)
			continue
		}
		lastSweep = w.sweep(ctx)
	}
	return nil
}

// sweep releases the jobs whose lock expired and returns the instant of the
// sweep by the queue's clock. A failure is logged: the next sweep tries again.
func (w *Worker) sweep(ctx context.Context) time.Time {
	at := w.q.cfg.Now()
	n, err := w.q.Sweep(ctx)
	switch {
	case err != nil && ctx.Err() == nil:
		w.log.ErrorContext(ctx, "sweeping the jobs failed", "error", err.Error())
	case n > 0:
		w.log.InfoContext(ctx, "released jobs with an expired lock", "jobs", n)
	}
	return at
}

// retryAfter logs the database error of a claim or a wait and pauses for the
// poll interval, or until ctx ends. The end of ctx is not an error: Run returns.
func (w *Worker) retryAfter(ctx context.Context, msg string, err error) {
	if ctx.Err() != nil {
		return
	}
	w.log.ErrorContext(ctx, msg, "error", err.Error())
	pause := time.NewTimer(w.q.cfg.PollInterval)
	defer pause.Stop()
	select {
	case <-pause.C:
	case <-ctx.Done():
	}
}

// process runs the handler of job and records the outcome. The record is written
// on a context that the stop of the worker does not cancel.
func (w *Worker) process(ctx context.Context, job *Job) {
	var cause error
	if h, ok := w.handlers[job.Kind]; ok {
		cause = w.call(ctx, h, job)
	} else {
		cause = fmt.Errorf("%w: %w", ErrPermanent, ErrUnknownKind)
	}

	recordCtx := context.WithoutCancel(ctx)
	// The payload is never logged: it can hold what the job is about.
	attrs := []any{"job_id", job.ID.String(), "kind", job.Kind, "queue", job.Queue, "attempt", job.Attempts}
	var err error
	if cause == nil {
		err = w.q.Complete(recordCtx, job.ID)
	} else {
		w.log.WarnContext(recordCtx, "job failed", append(attrs, "error", errorText(cause))...)
		err = w.q.Fail(recordCtx, job.ID, cause)
	}
	switch {
	case errors.Is(err, ErrNotRunning):
		// The job was swept while its handler ran.
		w.log.WarnContext(recordCtx, "job was released before its outcome was recorded", attrs...)
	case err != nil:
		w.log.ErrorContext(recordCtx, "recording the outcome of a job failed", append(attrs, "error", err.Error())...)
	}
}

// call runs h with job on a context that keeps the values of ctx, ignores its
// cancellation and ends after the visibility timeout. A panic of h is recovered
// and returned as the failure of the job.
func (w *Worker) call(ctx context.Context, h Handler, job *Job) (err error) {
	handlerCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.q.cfg.VisibilityTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("queue: handler panic: " + fmt.Sprint(r))
		}
	}()
	return h(handlerCtx, job)
}
