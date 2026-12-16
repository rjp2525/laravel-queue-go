# One worker, several queues in priority order

**Breaking:** only if a queue name has a comma in it, or you run `lqworker`
with a comma-separated `--queue` and counted on it working just the first
queue.

## What changed

A worker can consume several queues in priority order, like
`php artisan queue:work --queue=high,default,low`. List them in
`WorkerOptions.Queue` separated by commas:

```go
worker := mgr.Worker(queue.WorkerOptions{Queue: "high,default,low"})
```

Before each job the worker checks `high` first. It only takes a job from
`default` when `high` is empty and only from `low` when both are empty.

`RedisDriver.Pop` does the splitting, so it behaves the same if you call it
yourself. It also blocks the way Laravel does when `BlockFor` is set. Only the
first queue blocks and it skips that wait once, right after a lower queue
handed out a job. So with `BlockFor: 5 * time.Second` and an empty `high`, a
job on `low` waits up to five seconds. That's also true in Laravel.

`lqworker --queue=high,low` now works every queue it's given. It used to log a
message and work only the first one.

## What you need to do

Nothing, unless one of these applies:

- A queue name contains a comma. `RedisDriver.Pop` now treats it as a list.
  Rename the queue. Laravel's worker can't consume it either.
- You ran one worker per queue only because a worker couldn't take more than
  one. You can merge them into a single worker with a comma-separated `Queue`
  if you want priority order. Separate workers still work and are the way to
  go when each queue needs its own concurrency.
- You wrote your own `queue.Driver`. The worker passes `Queue` to `Pop` as it
  is, commas included, the same as before. Split it in your driver if you want
  priority order there too.
