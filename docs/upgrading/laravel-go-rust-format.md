# Laravel Go and Laravel Rust queues: `pkg/nativequeue`

**Breaking:** no. This adds a package and changes nothing that exists.

## What changed

Laravel Go (`go.laravel.com`) and Laravel Rust (`laravel-rust`) don't use the
PHP payload format. Both write a small JSON payload and keep each queue under
unprefixed `queues:{name}` keys. The new `pkg/nativequeue` package speaks that
format. It dispatches jobs by name, reserves them, renews the lease while a
handler runs and settles them the way the frameworks do. It also has a small
worker with tries and backoff.

```go
q := nativequeue.New(redisClient, 5*time.Second)
q.Dispatch(ctx, "default", "app/jobs.SendEmail", map[string]any{"to": "a@b.c"}, 0)
```

`pkg/queue` is untouched and still handles PHP Laravel jobs.

## What you need to do

Nothing. If you have a Laravel Go or Laravel Rust app, see the
[Laravel Go and Rust](https://laravel-queue-go.reno.sh/docs/laravel-go-rust/)
page.
