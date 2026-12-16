package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/events"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/failed"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/middleware"
)

type Handler func(ctx context.Context, job *Job) error

// ErrMaxAttemptsExceeded is the failure recorded for a job that is reserved
// again after it has already used all of its attempts, which means earlier
// runs never finished (for example the worker was killed mid-job).
var ErrMaxAttemptsExceeded = errors.New("job has been attempted too many times")

type Worker struct {
	driver         Driver
	options        WorkerOptions
	handlers       map[string]Handler
	defaultHandler Handler
	pipeline       *middleware.Pipeline
	events         *events.Bus
	failed         failed.Logger
	logger         *slog.Logger
	connection     string

	// fetchCancel cancels the context used by the fetch loop (driver.Pop and
	// the inter-poll sleep). Stop sets stopRequested and calls fetchCancel so
	// the worker stops claiming new jobs without aborting handlers that are
	// already running on the parent context passed to Run. stopRequested is
	// sticky across Run lifetimes so a Stop() before Run() makes the next Run
	// exit immediately.
	stopMu        sync.Mutex
	stopRequested bool
	fetchCancel   context.CancelFunc
}

func newWorker(
	driver Driver,
	opts WorkerOptions,
	handlers map[string]Handler,
	defaultHandler Handler,
	mw []middleware.Middleware,
	bus *events.Bus,
	fp failed.Logger,
	logger *slog.Logger,
	connection string,
) *Worker {
	if opts.Queue == "" {
		opts.Queue = DefaultQueueName
	}
	if opts.Sleep == 0 {
		opts.Sleep = 3 * time.Second
	}

	h := maps.Clone(handlers)
	if h == nil {
		h = make(map[string]Handler)
	}

	return &Worker{
		driver:         driver,
		options:        opts,
		handlers:       h,
		defaultHandler: defaultHandler,
		pipeline:       middleware.NewPipeline(mw...),
		events:         bus,
		failed:         fp,
		logger:         logger,
		connection:     connection,
	}
}

// NewWorker creates a standalone worker without a Manager.
func NewWorker(driver Driver, opts WorkerOptions) *Worker {
	return newWorker(
		driver, opts,
		make(map[string]Handler), nil, nil,
		events.NewBus(), failed.NullProvider{},
		slog.Default(), DefaultConnection,
	)
}

func (w *Worker) Register(jobName string, handler Handler) { w.handlers[jobName] = handler }
func (w *Worker) RegisterDefault(handler Handler)          { w.defaultHandler = handler }
func (w *Worker) Use(m ...middleware.Middleware)           { w.pipeline.Use(m...) }
func (w *Worker) SetFailedProvider(p failed.Logger)        { w.failed = p }
func (w *Worker) SetLogger(l *slog.Logger)                 { w.logger = l }

func (w *Worker) On(eventType events.EventType, listener events.Listener) {
	w.events.On(eventType, listener)
}

// Run starts the worker loop. Blocks until the parent context is cancelled,
// Stop is called, or worker limits (MaxJobs / MaxTime) are reached. When Stop
// is the trigger, in-flight handlers keep running on the parent context until
// they finish; Run only returns after they drain. Callers that want a hard
// deadline for that drain should cancel the parent context after Stop.
func (w *Worker) Run(ctx context.Context) error {
	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	w.stopMu.Lock()
	w.fetchCancel = cancel
	alreadyStopped := w.stopRequested
	w.stopMu.Unlock()

	if alreadyStopped {
		cancel()
	}

	// Fired once, whatever ends the loop: cancellation, Stop, MaxJobs,
	// MaxTime or an empty queue with StopOnEmpty. In-flight jobs have
	// finished by then.
	defer w.events.Fire(events.Event{Type: events.WorkerStopping})

	if w.options.Concurrency <= 1 {
		return w.runSingle(ctx, fetchCtx)
	}
	return w.runConcurrent(ctx, fetchCtx)
}

// Stop signals the worker to stop pulling new jobs. In-flight handlers continue
// running on the context that was passed to Run; the call returns immediately
// without waiting for them. Safe to call multiple times and before Run starts;
// in the latter case the next Run will exit as soon as it enters its fetch loop.
func (w *Worker) Stop() {
	w.stopMu.Lock()
	defer w.stopMu.Unlock()

	w.stopRequested = true
	if w.fetchCancel != nil {
		w.fetchCancel()
	}
}

type fetchResult int

const (
	fetchGotJob fetchResult = iota
	fetchEmpty
	fetchStop // context cancelled or limits reached
	fetchError
)

// fetchJob reserves the next job. jobsProcessed is the number of jobs already
// handed out, which is what MaxJobs limits.
func (w *Worker) fetchJob(fetchCtx context.Context, jobsProcessed int, startTime time.Time) (*RawJob, fetchResult) {
	if fetchCtx.Err() != nil {
		return nil, fetchStop
	}

	if w.options.MaxJobs > 0 && jobsProcessed >= w.options.MaxJobs {
		return nil, fetchStop
	}
	if w.options.MaxTime > 0 && int(time.Since(startTime).Seconds()) >= w.options.MaxTime {
		return nil, fetchStop
	}

	raw, err := w.driver.Pop(fetchCtx, w.options.Queue)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, fetchStop
		}
		w.logger.Error("pop failed", "error", err)
		if !w.sleepOrStop(fetchCtx, w.options.Sleep) {
			return nil, fetchStop
		}
		return nil, fetchError
	}

	if raw == nil {
		if w.options.StopOnEmpty {
			return nil, fetchStop
		}
		if !w.sleepOrStop(fetchCtx, w.options.Sleep) {
			return nil, fetchStop
		}
		return nil, fetchEmpty
	}

	return raw, fetchGotJob
}

// sleepOrStop sleeps for d but returns false immediately if fetchCtx is
// cancelled. Replaces bare time.Sleep so Stop() doesn't have to wait out the
// inter-poll backoff before the worker actually exits.
func (w *Worker) sleepOrStop(fetchCtx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-fetchCtx.Done():
		return false
	}
}

func (w *Worker) runSingle(ctx, fetchCtx context.Context) error {
	var jobsProcessed int
	startTime := time.Now()

	for {
		raw, result := w.fetchJob(fetchCtx, jobsProcessed, startTime)
		switch result {
		case fetchStop:
			return ctx.Err()
		case fetchEmpty, fetchError:
			continue
		}
		w.process(ctx, raw)
		jobsProcessed++
	}
}

func (w *Worker) runConcurrent(ctx, fetchCtx context.Context) error {
	var (
		wg          sync.WaitGroup
		jobsStarted int
		startTime   = time.Now()
	)

	sem := make(chan struct{}, w.options.Concurrency)

	for {
		// Take a slot before reserving a job. A job popped while every slot
		// is busy would sit in the reserved set with its retry_after clock
		// running, and could be handed to another worker before this one
		// even starts it.
		select {
		case sem <- struct{}{}:
		case <-fetchCtx.Done():
			wg.Wait()
			return ctx.Err()
		}

		raw, result := w.fetchJob(fetchCtx, jobsStarted, startTime)
		if result != fetchGotJob {
			<-sem
			if result == fetchStop {
				wg.Wait()
				return ctx.Err()
			}
			continue
		}

		// Counted when started, not when finished, so that MaxJobs is not
		// overshot by the jobs still in flight.
		jobsStarted++
		wg.Go(func() {
			defer func() { <-sem }()
			w.process(ctx, raw)
		})
	}
}

func (w *Worker) process(ctx context.Context, raw *RawJob) {
	start := time.Now()

	job, err := parseJob(ctx, raw, w.driver, w.options.Encrypter)
	if err != nil {
		w.failUnparseable(context.WithoutCancel(ctx), raw, err)
		return
	}

	if job.alreadyExceedsMaxAttempts(w.options.MaxTries) {
		// Uncancellable: the failure must be recorded even during shutdown.
		w.fail(context.WithoutCancel(ctx), job, fmt.Errorf("%s: %w", job.DisplayName(), ErrMaxAttemptsExceeded), 0)
		return
	}

	w.events.Fire(events.Event{
		Type:    events.JobProcessing,
		JobUUID: job.UUID(),
		JobName: job.DisplayName(),
		Payload: job.Raw().reserved(),
		Queue:   job.Queue(),
		Attempt: job.Attempts(),
	})

	handler := w.resolveHandler(job)
	if handler == nil {
		w.fail(context.WithoutCancel(ctx), job, fmt.Errorf("%w for %s", ErrNoHandler, job.DisplayName()), 0)
		return
	}

	err = w.runHandler(ctx, job, handler)

	duration := time.Since(start)

	if err != nil {
		// Recording the outcome must not be skipped because the worker is
		// shutting down.
		w.handleFailure(context.WithoutCancel(ctx), job, err, duration)
		return
	}

	if err := w.dispatchNextInChain(context.WithoutCancel(ctx), job); err != nil {
		if errors.Is(err, ErrChain) {
			w.fail(context.WithoutCancel(ctx), job, err, duration)
		} else {
			w.handleFailure(context.WithoutCancel(ctx), job, err, duration)
		}
		return
	}

	// Like Laravel, a batch that can't be updated makes the job fail this attempt.
	if err := w.recordBatch(context.WithoutCancel(ctx), job, false); err != nil {
		w.handleFailure(context.WithoutCancel(ctx), job, err, duration)
		return
	}

	if deleteErr := job.Delete(); deleteErr != nil {
		w.logger.Error("failed to delete job", "job", job.DisplayName(), "error", deleteErr)
	}

	w.events.Fire(events.Event{
		Type:     events.JobProcessed,
		JobUUID:  job.UUID(),
		JobName:  job.DisplayName(),
		Payload:  job.Raw().reserved(),
		Queue:    job.Queue(),
		Attempt:  job.Attempts(),
		Duration: duration,
	})
}

func (w *Worker) handleFailure(ctx context.Context, job *Job, jobErr error, duration time.Duration) {
	w.events.Fire(events.Event{
		Type:    events.JobExceptionOccurred,
		JobUUID: job.UUID(),
		JobName: job.DisplayName(),
		Payload: job.Raw().reserved(),
		Queue:   job.Queue(),
		Attempt: job.Attempts(),
		Error:   jobErr,
	})

	if failsOnTimeout(job, jobErr) {
		w.fail(ctx, job, jobErr, duration)
		return
	}

	if releaseErr, ok := errors.AsType[*middleware.ReleaseError](jobErr); ok {
		if err := job.Release(releaseErr.Delay); err != nil {
			w.logger.Error("failed to release job", "job", job.DisplayName(), "error", err)
		}
		return
	}

	if !job.willExceedMaxAttempts(w.options.MaxTries) {
		delay := w.options.Backoff
		if job.payload.HasBackoff() {
			delay = job.BackoffDuration()
		}
		if err := job.Release(delay); err != nil {
			w.logger.Error("failed to release job", "job", job.DisplayName(), "error", err)
		}
		w.events.Fire(events.Event{
			Type:    events.JobReleasedAfterError,
			JobUUID: job.UUID(),
			JobName: job.DisplayName(),
			Payload: job.Raw().reserved(),
			Queue:   job.Queue(),
			Error:   jobErr,
		})
		return
	}

	w.fail(ctx, job, jobErr, duration)
}

// fail removes the job from the queue for good and records it as failed.
func (w *Worker) fail(ctx context.Context, job *Job, jobErr error, duration time.Duration) {
	if err := job.Delete(); err != nil {
		w.logger.Error("failed to delete failed job", "job", job.DisplayName(), "error", err)
	}

	if err := w.recordBatch(ctx, job, true); err != nil {
		w.logger.Error("failed to record failed job in its batch", "job", job.DisplayName(), "error", err)
	}

	if logErr := w.failed.Log(ctx, failed.Record{
		UUID:       job.UUID(),
		Connection: w.connection,
		Queue:      job.Queue(),
		Payload:    []byte(job.Raw().Body),
		Exception:  fmt.Sprintf("%+v", jobErr),
	}); logErr != nil {
		w.logger.Error("failed to log failed job", "job", job.DisplayName(), "error", logErr)
	}

	w.events.Fire(events.Event{
		Type:     events.JobFailed,
		JobUUID:  job.UUID(),
		JobName:  job.DisplayName(),
		Payload:  job.Raw().reserved(),
		Queue:    job.Queue(),
		Attempt:  job.Attempts(),
		Error:    jobErr,
		Duration: duration,
	})

	w.logger.Error("job failed permanently",
		"job", job.DisplayName(),
		"uuid", job.UUID(),
		"attempts", job.Attempts(),
		"error", jobErr,
	)
}

func (w *Worker) resolveHandler(job *Job) Handler {
	if h := w.closureHandler(job); h != nil {
		return h
	}
	if h, ok := w.handlers[job.CommandName()]; ok {
		return h
	}
	if h, ok := w.handlers[job.DisplayName()]; ok {
		return h
	}
	return w.defaultHandler
}
