# Queued closures

**Breaking:** no. A named closure now goes to the handler registered under its name before any `CallQueuedClosure` or default handler.

## What changed

Jobs dispatched with `dispatch(function () { ... })` used to be useless in Go. A handler only saw a command it couldn't read.

- `job.Closure()` decodes the closure. It returns its `Name`, its PHP source in `Code`, the `use` variables in `Use`, the bound class in `Scope` and the bound object in `This`. Go still can't run the code.
- Laravel signs closures with the `APP_KEY`. `job.Closure()` checks that HMAC the way `laravel/serializable-closure` does, with the current key from `WorkerOptions.Encrypter`. A closure that was changed after signing returns `queue.ErrInvalidClosureSignature`. So does an unsigned closure while a key is set. A signed closure with no key returns `queue.ErrMissingClosureKey`.
- A closure named in PHP with `->name('ship-order')` is routed to the handler registered as `ship-order`. The worker checks the closure before that handler runs, so a tampered closure fails like it would in Laravel.

## What you need to do

Nothing, unless you want Go to take closure jobs.

To do that, name the closure in PHP and register a handler under the name. Give the worker your key so it can check signatures:

```go
enc, err := queue.NewEncrypter(cfg.AppKey, "AES-256-CBC")
if err != nil {
    log.Fatal(err)
}
w := mgr.Worker(queue.WorkerOptions{Queue: "default", Encrypter: enc})
w.Register("ship-order", func(ctx context.Context, job *queue.Job) error {
    c, err := job.Closure()
    if err != nil {
        return err
    }
    return ship(ctx, c.Use["order"].(string))
})
```

If you registered a handler for `Illuminate\Queue\CallQueuedClosure` and also registered a plain name that matches a closure's `->name()`, that closure now goes to the named handler.
