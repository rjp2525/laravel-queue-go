package nativequeue

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

// Handler runs a job. An error or a panic fails the attempt.
type Handler func(ctx context.Context, job *Job) error

// ErrUnknownJob is the failure of a job that no handler is registered for.
var ErrUnknownJob = errors.New("nativequeue: no handler is registered for the job")

// ErrMaxAttemptsExceeded is the failure of a job reserved again after it
// used its tries, because earlier runs never finished.
var ErrMaxAttemptsExceeded = errors.New("nativequeue: the job has been attempted more times than its tries allow")

// ErrRetryFor is the failure of a job whose RetryFor ended before it could
// run again.
var ErrRetryFor = errors.New("nativequeue: the job has run out of its RetryFor")

// ErrTimeout is the cause the handler's ctx is canceled with when an attempt
// runs longer than its Timeout.
var ErrTimeout = errors.New("nativequeue: the job ran longer than its timeout")

type WorkerOptions struct {
	// Queues are reserved from in order.
	Queues []string
	// Tries is how many attempts a job gets. Zero means one, like the
	// frameworks.
	Tries int
	// Backoff is the delay before each retry. Retry n waits Backoff[n-1]
	// and the last entry repeats. Empty retries at once.
	Backoff []time.Duration
	// Failed is called after a job that failed for good is deleted. A job
	// that ran but whose chain can't continue fails with ErrChain.
	Failed func(ctx context.Context, job *Job, err error)
	// FailedJobs, when set, keeps each job that failed for good in the
	// app's failed jobs table before Failed is called.
	FailedJobs *FailedJobs
}

// JobOptions are a job's own limits, like Laravel Go's queue.Options and
// Laravel Rust's #[job(...)] options.
type JobOptions struct {
	// Tries replaces WorkerOptions.Tries when it's above zero.
	Tries int
	// Backoff replaces WorkerOptions.Backoff when it isn't nil.
	Backoff []time.Duration
	// Timeout cancels the handler's ctx with ErrTimeout once an attempt runs
	// this long. The attempt then fails and is retried like any other. Zero
	// means no limit.
	Timeout time.Duration
	// RetryFor is how long after dispatch the job may still be retried. When
	// it's above zero it replaces Tries, and a retry that would come back
	// after it fails the job for good with ErrRetryFor.
	RetryFor time.Duration
}

type registration struct {
	handler Handler
	opts    JobOptions
}

type Worker struct {
	q         *Queue
	opts      WorkerOptions
	handlers  map[string]registration
	heartbeat time.Duration
}

func NewWorker(q *Queue, opts WorkerOptions) *Worker {
	return &Worker{q: q, opts: opts, handlers: map[string]registration{}, heartbeat: Heartbeat}
}

// Register runs jobs named name with h.
func (w *Worker) Register(name string, h Handler) { w.RegisterWith(name, JobOptions{}, h) }

// RegisterWith runs jobs named name with h and the job's own options.
func (w *Worker) RegisterWith(name string, opts JobOptions, h Handler) {
	w.handlers[name] = registration{handler: h, opts: w.defaults(opts)}
}

// defaults fills the options a job leaves unset from the worker's.
func (w *Worker) defaults(opts JobOptions) JobOptions {
	if opts.Tries <= 0 {
		opts.Tries = w.opts.Tries
	}
	if opts.Backoff == nil {
		opts.Backoff = w.opts.Backoff
	}

	return opts
}

// Run processes jobs one at a time until ctx is canceled. It returns the
// first Redis error or the first failed job it couldn't write to
// FailedJobs. A job already running finishes and is settled.
func (w *Worker) Run(ctx context.Context) error {
	if w.opts.FailedJobs != nil {
		if err := w.opts.FailedJobs.validate(); err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		job, err := w.q.Reserve(ctx, w.opts.Queues...)
		switch {
		case job != nil:
			err = w.process(ctx, job, err)
		case err == nil && w.q.blockFor <= 0:
			// shortcut: polls every second without blockFor, pass a blockFor to New for instant pickup.
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
		if err != nil && ctx.Err() == nil {
			return err
		}
	}

	return nil
}

// process runs job or fails it with readErr when it couldn't be read. Then it
// settles it.
func (w *Worker) process(ctx context.Context, job *Job, readErr error) error {
	settle := context.WithoutCancel(ctx)
	r, ok := w.handlers[job.Name]
	if !ok {
		r.opts = w.defaults(JobOptions{})
	}
	opts := r.opts
	tries := max(opts.Tries, 1)
	err := readErr
	switch {
	case err != nil:
	case opts.expiresWithin(job, 0):
		err = fmt.Errorf("%s: %w", job.Name, ErrRetryFor)
	case opts.RetryFor <= 0 && job.Attempts > tries:
		err = fmt.Errorf("%s: %w", job.Name, ErrMaxAttemptsExceeded)
	case !ok:
		err = fmt.Errorf("%w: %s", ErrUnknownJob, job.Name)
	default:
		if err = w.run(ctx, job, r.handler, opts.Timeout); err == nil {
			if err = job.dispatchNext(settle); err == nil {
				_, err = job.Delete(settle)
			}
			if !errors.Is(err, ErrChain) {
				return err
			}
			break
		}
		delay := opts.backoff(job.Attempts)
		switch {
		case opts.expiresWithin(job, delay):
			err = fmt.Errorf("%s: %w: %w", job.Name, ErrRetryFor, err)
		case opts.RetryFor > 0 || job.Attempts < tries:
			_, err = job.Release(settle, delay)
			return err
		}
	}

	held, settleErr := job.Delete(settle)
	if held && w.opts.FailedJobs != nil {
		settleErr = w.opts.FailedJobs.record(settle, job, err)
	}
	if held && w.opts.Failed != nil {
		w.opts.Failed(settle, job, err)
	}

	return settleErr
}

// run calls h, renewing the job's lease until it returns. Like Laravel Go,
// a timeout cancels ctx and then waits for h to return.
func (w *Worker) run(ctx context.Context, job *Job, h Handler, timeout time.Duration) (err error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, timeout, fmt.Errorf("%w of %s", ErrTimeout, timeout))
		defer cancel()
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(w.heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				// A failed renewal is retried on the next tick. A lost
				// reservation can't be won back.
				if held, err := job.Renew(context.WithoutCancel(ctx)); err == nil && !held {
					return
				}
			}
		}
	}()
	defer func() {
		if r := recover(); r != nil {
			err = &queue.PanicError{Value: r, Stack: debug.Stack()}
		} else if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			err = context.Cause(ctx)
		}
	}()

	return h(ctx, job)
}

func (o JobOptions) backoff(attempt int) time.Duration {
	if len(o.Backoff) == 0 {
		return 0
	}

	return o.Backoff[min(max(attempt-1, 0), len(o.Backoff)-1)]
}

// expiresWithin reports whether the job's RetryFor ends within d, counted
// in whole seconds from dispatch as the frameworks do.
func (o JobOptions) expiresWithin(job *Job, d time.Duration) bool {
	return o.RetryFor > 0 && job.dispatchedAt+int64(o.RetryFor/time.Second) <= time.Now().Add(d).Unix()
}
