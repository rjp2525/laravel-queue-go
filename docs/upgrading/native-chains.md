# Laravel Go and Laravel Rust chains

**Breaking:** no. A worker that used to end a chain now continues it.

## What changed

`nativequeue.Worker` now dispatches the next job of a chain once a job succeeds. Laravel Go
nests each link as `{"job":{...}}` and Laravel Rust stores it flat. Neither framework reads
the other's chains, but the worker reads both. The rest of the chain is copied as it was
stored, so the framework that dispatched it can still pick up the next job.

The next job goes on the chain's `queue` when it has one and on the current job's queue when
it doesn't. It keeps the job's `context`, `hidden_context` and `group`.

A chain that goes on to a batch can't continue, because this package doesn't dispatch
batches. The job then fails for good with `ErrChain` and `Failed` is called.

## What you need to do

Nothing. If you continued chains by hand in a handler, drop that code or the next job runs
twice.
