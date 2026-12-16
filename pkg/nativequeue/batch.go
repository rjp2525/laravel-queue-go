package nativequeue

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

// ErrNoBatches is the failure of a batch's job, or of a chain that continues
// with a batch, on a worker without WorkerOptions.Batches.
var ErrNoBatches = errors.New("nativequeue: the worker keeps no batches")

// ErrUnknownCallback is why a callback that no handler is registered for
// fails.
var ErrUnknownCallback = errors.New("nativequeue: no callback is registered")

// Batch is a batch as Laravel Go and Laravel Rust keep it.
type Batch struct {
	ID          string
	Name        string
	TotalJobs   int
	PendingJobs int
	FailedJobs  int
	CreatedAt   time.Time
	CancelledAt *time.Time
	FinishedAt  *time.Time
}

// Call is a call of a batch's then, catch or finally callback, or of a
// chain's catch callback.
type Call struct {
	// Name is the callback's job name in Laravel Go or its callback name in
	// Laravel Rust.
	Name string
	// Method is "then", "catch" or "finally".
	Method string
	Data   json.RawMessage
	// Batch is nil for a chain's catch callback.
	Batch *Batch
	// Err is the failure that a catch callback is called for.
	Err error
}

// Callback runs a callback. The frameworks call callbacks without queueing
// them, so a failed callback is logged and not retried.
type Callback func(ctx context.Context, call *Call) error

// RegisterCallback runs callbacks named name with cb.
func (w *Worker) RegisterCallback(name string, cb Callback) { w.callbacks[name] = cb }

// batchSpec is a batch that a chain continues with, ready to store.
type batchSpec struct {
	id      string
	name    *string
	members []chain
	options []byte
}

type batchOptions struct {
	AllowFailures bool              `json:"allow_failures"`
	Then          []json.RawMessage `json:"then"`
	Catch         []json.RawMessage `json:"catch"`
	Finally       []json.RawMessage `json:"finally"`
	// Next is the chain that continues after a Laravel Go batch.
	Next chain `json:"next"`
	// Continuation is the chain that continues after a Laravel Rust batch,
	// and the batch that chain is a member of.
	Continuation *struct {
		Chain    chain  `json:"chain"`
		MemberOf string `json:"member_of"`
	} `json:"continuation"`
}

// prepareBatch reads the batch raw that a chain continues with before rest.
// Like the framework that wrote it, it gives the batch's jobs the chain's
// routing and keeps rest in its options. batch is the batch the chain is a
// member of.
func prepareBatch(raw json.RawMessage, rest chain, batch string) (*batchSpec, error) {
	var spec chain
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	b := &batchSpec{id: spec.str("id")}
	if spec["name"] != nil {
		if err := json.Unmarshal(spec["name"], &b.name); err != nil {
			return nil, err
		}
	}
	if spec["jobs"] != nil {
		if err := json.Unmarshal(spec["jobs"], &b.members); err != nil {
			return nil, err
		}
	}
	if slices.ContainsFunc(b.members, func(m chain) bool { return m == nil }) {
		return nil, errors.New("a batched job is null")
	}
	var options chain
	if spec["options"] != nil {
		if err := json.Unmarshal(spec["options"], &options); err != nil {
			return nil, err
		}
	}
	if options == nil {
		options = chain{}
	}

	var err error
	if goShaped(append(slices.Clone(b.members), rest)...) {
		// Laravel Go's dispatchChain and dispatchBatch.
		if b.name == nil {
			b.name = new(string)
		}
		for _, key := range []string{"connection", "queue", "group"} {
			if spec.str(key) == "" && rest.str(key) != "" {
				spec[key] = rest[key]
			}
			for _, m := range b.members {
				if m.str(key) == "" && spec.str(key) != "" {
					m[key] = spec[key]
				}
			}
		}
		options["next"], err = json.Marshal(rest)
	} else {
		// Laravel Rust's BatchSpec::dispatch and push.
		for _, key := range []string{"connection", "queue"} {
			if options.str(key) == "" && rest.str(key) != "" {
				options[key] = rest[key]
			}
			for _, m := range b.members {
				if options.str(key) != "" {
					m[key] = options[key]
				}
			}
		}
		continuation := map[string]any{"chain": rest}
		if batch != "" {
			continuation["member_of"] = batch
		}
		options["continuation"], err = json.Marshal(continuation)
	}
	if err != nil {
		return nil, err
	}
	b.options, err = json.Marshal(options)

	return b, err
}

// goShaped reports whether chains were written by Laravel Go, which nests
// each job as {"job":{...}}, rather than by Laravel Rust. Chains without a
// job read as Laravel Go's, since then nothing tells and nothing continues.
func goShaped(chains ...chain) bool {
	for _, c := range chains {
		links, _ := c.links()
		for _, raw := range links {
			var outer struct {
				Job   json.RawMessage `json:"job"`
				Batch struct {
					Jobs []chain `json:"jobs"`
				} `json:"batch"`
			}
			if json.Unmarshal(raw, &outer) != nil {
				continue
			}
			if len(outer.Job) > 0 {
				return outer.Job[0] == '{'
			}
			if len(outer.Batch.Jobs) > 0 {
				return goShaped(outer.Batch.Jobs...)
			}
		}
	}

	return true
}

// dispatchBatch stores the batch raw that a chain continues with before
// rest, then dispatches each of its jobs. batch is the batch the chain is a
// member of.
func (w *Worker) dispatchBatch(ctx context.Context, job *Job, s *stored, raw json.RawMessage, rest chain, batch string) error {
	store := w.opts.Batches
	if store == nil {
		return chainError(job, ErrNoBatches)
	}
	b, err := prepareBatch(raw, rest, batch)
	if err != nil {
		return chainError(job, err)
	}
	var members []string
	for _, m := range b.members {
		ids, err := m.memberIDs()
		if err != nil {
			return chainError(job, err)
		}
		members = append(members, ids...)
	}
	// shortcut: a Redis error partway through leaves the rest of the batch undispatched, as in Laravel Go. Cancel the batch like Laravel Rust if that bites.
	created, err := store.create(ctx, b, members)
	if err != nil || !created {
		return err
	}
	if len(members) == 0 {
		var options batchOptions
		if err := json.Unmarshal(b.options, &options); err != nil {
			return chainError(job, err)
		}

		return w.fire(ctx, job, s, b.id, &reached{then: true, finally: true, options: options}, nil)
	}
	for _, m := range b.members {
		if err := w.dispatchChain(ctx, job, s, m, b.id); err != nil {
			return err
		}
	}

	return nil
}

// continueChain records the success of job in its batch, if it has one,
// then dispatches the next step of its chain.
func (w *Worker) continueChain(ctx context.Context, job *Job, s *stored) error {
	if s.Batch != "" {
		rest, err := s.Chain.memberIDs()
		if err != nil {
			return chainError(job, err)
		}
		if err := w.record(ctx, job, s, s.Batch, job.ID, memberSucceeded, rest, nil); err != nil {
			return err
		}
	}

	return w.dispatchChain(ctx, job, s, s.Chain, s.Batch)
}

// skip records job as skipped in its canceled batch, with the rest of its
// chain, and deletes it.
func (w *Worker) skip(ctx context.Context, job *Job, s *stored) error {
	rest, err := s.Chain.memberIDs()
	if err == nil {
		err = w.record(ctx, job, s, s.Batch, job.ID, memberSkipped, rest, nil)
	}
	if err != nil {
		return err
	}
	_, err = job.Delete(ctx)

	return err
}

// failChainAndBatch calls the chain's catch callbacks and records job as
// failed in its batch, with the rest of its chain skipped.
func (w *Worker) failChainAndBatch(ctx context.Context, job *Job, s *stored, failure error) {
	for _, callback := range s.Chain.callbacks("catch") {
		w.call(ctx, callback, "catch", nil, failure)
	}
	if s.Batch == "" || w.opts.Batches == nil {
		return
	}
	rest, err := s.Chain.memberIDs()
	if err == nil {
		err = w.record(ctx, job, s, s.Batch, job.ID, memberFailed, rest, failure)
	}
	if err != nil {
		w.logger().ErrorContext(ctx, "nativequeue: the job's failure couldn't be recorded in its batch", "job", job.Name, "batch", s.Batch, "error", err)
	}
}

// record records how member of batch ended, then calls the callbacks that
// makes due and continues the chain after the batch once it has finished.
func (w *Worker) record(ctx context.Context, job *Job, s *stored, batch, member, to string, rest []string, failure error) error {
	due, err := w.opts.Batches.record(ctx, batch, member, to, rest)
	if err != nil || due == nil {
		return err
	}

	return w.fire(ctx, job, s, batch, due, failure)
}

func (w *Worker) fire(ctx context.Context, job *Job, s *stored, id string, due *reached, failure error) error {
	batch, err := w.opts.Batches.find(ctx, id)
	if err != nil {
		return err
	}
	o := due.options
	if due.catch {
		failure = cmp.Or(failure, fmt.Errorf("nativequeue: a batch in a chain of the batch %s was cancelled", id))
		for _, callback := range o.Catch {
			w.call(ctx, callback, "catch", batch, failure)
		}
		if !o.AllowFailures && o.Continuation != nil {
			for _, callback := range o.Continuation.Chain.callbacks("catch") {
				w.call(ctx, callback, "catch", nil, failure)
			}
		}
	}
	if due.then {
		for _, callback := range o.Then {
			w.call(ctx, callback, "then", batch, nil)
		}
	}
	if !due.finally {
		return nil
	}
	for _, callback := range o.Finally {
		w.call(ctx, callback, "finally", batch, nil)
	}

	if c := o.Continuation; c != nil {
		// Laravel Rust's go_on: the batch ends as a step of the batch its
		// chain is a member of.
		to := memberSucceeded
		var rest []string
		if due.cancelled {
			to = memberFailed
			if rest, err = c.Chain.memberIDs(); err != nil {
				return chainError(job, err)
			}
		} else if err := w.dispatchChain(ctx, job, s, c.Chain, c.MemberOf); err != nil {
			return err
		}
		if c.MemberOf == "" {
			return nil
		}

		return w.record(ctx, job, s, c.MemberOf, id, to, rest, nil)
	}
	if due.cancelled {
		return nil
	}

	return w.dispatchChain(ctx, job, s, o.Next, "")
}

// call calls the callback raw. Laravel Go stores it as {"job":..,"data":..}
// and Laravel Rust as {"callback":..,"data":..}.
func (w *Worker) call(ctx context.Context, raw json.RawMessage, method string, batch *Batch, failure error) {
	var c struct {
		Job      string          `json:"job"`
		Callback string          `json:"callback"`
		Data     json.RawMessage `json:"data"`
	}
	err := json.Unmarshal(raw, &c)
	name := cmp.Or(c.Job, c.Callback)
	if err == nil {
		err = w.callback(ctx, &Call{Name: name, Method: method, Data: c.Data, Batch: batch, Err: failure})
	}
	if err != nil {
		w.logger().ErrorContext(ctx, "nativequeue: a callback failed", "callback", name, "method", method, "error", err)
	}
}

func (w *Worker) callback(ctx context.Context, call *Call) (err error) {
	cb, ok := w.callbacks[call.Name]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownCallback, call.Name)
	}
	defer func() {
		if r := recover(); r != nil {
			err = &queue.PanicError{Value: r, Stack: debug.Stack()}
		}
	}()

	return cb(ctx, call)
}
