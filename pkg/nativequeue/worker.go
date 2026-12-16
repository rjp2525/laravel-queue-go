package nativequeue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	// Batches is where the frameworks keep batches. Without it, a batch's
	// job and a chain that continues with a batch fail with ErrNoBatches.
	Batches *Batches
	// Logger logs the failures of callbacks and of recording a failed job
	// in its batch. Nil means slog.Default().
	Logger *slog.Logger
}

type Worker struct {
	q         *Queue
	opts      WorkerOptions
	handlers  map[string]Handler
	callbacks map[string]Callback
	heartbeat time.Duration
}

func NewWorker(q *Queue, opts WorkerOptions) *Worker {
	return &Worker{q: q, opts: opts, handlers: map[string]Handler{}, callbacks: map[string]Callback{}, heartbeat: Heartbeat}
}

// Register runs jobs named name with h.
func (w *Worker) Register(name string, h Handler) { w.handlers[name] = h }

// Run processes jobs one at a time until ctx is canceled. It returns the
// first Redis or database error. A job already running finishes and is settled.
func (w *Worker) Run(ctx context.Context) error {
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
	tries := max(w.opts.Tries, 1)
	handler, ok := w.handlers[job.Name]
	var s stored
	err := readErr
	if err == nil {
		if err = json.Unmarshal(job.Payload, &s); err != nil {
			err = chainError(job, err)
		}
	}
	switch {
	case err != nil:
	case job.Attempts > tries:
		err = fmt.Errorf("%s: %w", job.Name, ErrMaxAttemptsExceeded)
	case !ok:
		err = fmt.Errorf("%w: %s", ErrUnknownJob, job.Name)
	case s.Batch != "" && w.opts.Batches == nil:
		err = fmt.Errorf("%w: %s is in the batch %s", ErrNoBatches, job.Name, s.Batch)
	default:
		if s.Batch != "" {
			cancelled, err := w.opts.Batches.cancelled(settle, s.Batch)
			if err != nil {
				return err
			}
			if cancelled {
				return w.skip(settle, job, &s)
			}
		}
		if err = w.run(ctx, job, handler); err == nil {
			if err = w.continueChain(settle, job, &s); err == nil {
				_, err = job.Delete(settle)
			}
			if !errors.Is(err, ErrChain) {
				return err
			}
			break
		}
		if job.Attempts < tries {
			_, err = job.Release(settle, w.backoff(job.Attempts))
			return err
		}
	}

	held, deleteErr := job.Delete(settle)
	if held {
		w.failChainAndBatch(settle, job, &s, err)
		if w.opts.Failed != nil {
			w.opts.Failed(settle, job, err)
		}
	}

	return deleteErr
}

// run calls h, renewing the job's lease until it returns.
func (w *Worker) run(ctx context.Context, job *Job, h Handler) (err error) {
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
		}
	}()

	return h(ctx, job)
}

func (w *Worker) backoff(attempt int) time.Duration {
	if len(w.opts.Backoff) == 0 {
		return 0
	}

	return w.opts.Backoff[min(max(attempt-1, 0), len(w.opts.Backoff)-1)]
}

func (w *Worker) logger() *slog.Logger {
	if w.opts.Logger != nil {
		return w.opts.Logger
	}

	return slog.Default()
}
