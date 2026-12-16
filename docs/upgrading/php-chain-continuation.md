# The worker continues Laravel chains

**Breaking:** yes, if a handler dispatches the next job of a chain by hand. That job now runs twice.

## What changed

`queue.Worker` now dispatches the next job of a chain once a job succeeds. It does what Laravel's `Queueable::dispatchNextJobInChain` does. The next job gets the rest of the chain and the chain's `chainConnection`, `chainQueue` and catch callbacks. It goes on its own `queue` when it has one and on `chainQueue` when it doesn't. A `delay` on the job delays it. The payload is written in the format of the Laravel version that wrote the job that just ran.

Nothing is dispatched when the handler returns an error. If the push fails the job is retried like any other failure, as in Laravel.

A few things work differently from Laravel because Go can't see the PHP class:

- **Payload values from the class.** `tries`, `backoff`, `timeout` and the rest are read from the serialized job. Laravel leaves out properties that still have their default value. So `public $tries = 4;` on the class doesn't reach the payload. Neither do methods like `backoff()` or attributes like `#[Tries(4)]`. Laravel's worker then uses its `--tries`, `--backoff` and `--timeout`. Values you set on the instance before dispatching, like `$job->tries = 4` or `->delay(5)`, are kept.
- **Encryption.** I can't tell if the next class implements `ShouldBeEncrypted`. So with `WorkerOptions.Encrypter` set the next job is encrypted when the job that ran was encrypted or the next one has `$shouldBeEncrypted = true`. Laravel's worker decrypts any job it gets, so encrypting one too many is harmless.
- **Catch callbacks.** They are PHP closures. They are passed along unchanged and run if a later job fails in a Laravel worker. When a job fails in the Go worker they don't run.
- **Connections.** The worker can only push to its own driver. If the next job's `connection` (or the chain's `chainConnection`) names another connection than the worker's, the job fails for good with `queue.ErrChain`. Set the worker's name with `Manager.SetConnection`. It defaults to `redis`, like Laravel's.
- **Default queue.** A job with no `queue` and no `chainQueue` goes on `default`, the queue Laravel uses out of the box.

A chain that goes on to a batch passes through like any other job. Laravel's worker dispatches the batch when it runs that step.

## What you need to do

If a handler dispatched the next job of a chain itself, drop that code. If you declare `$tries`, `$backoff` or `$timeout` on chained job classes and Go runs the job before them, pass the same values to `queue:work` or set them on the instance when you build the chain.
