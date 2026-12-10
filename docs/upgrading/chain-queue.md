# Chains stay on the queue they were dispatched to

**Breaking:** no API changes. Chains dispatched to a queue other than `default` now continue on that queue.

## What changed

Laravel's worker sends the next job in a chain to the first job's `chainQueue`. When that is empty it uses the connection's default queue. `DispatchWithOptions` never set it, so a chain dispatched to `podcasts` ran its first job on `podcasts` and every job after it on `default`. If no worker listened on `default`, the rest of the chain sat there forever.

The dispatcher now does what `Bus::chain([...])->onQueue('podcasts')->dispatch()` does. It sets `chainQueue` on the first job, and sets `queue` too when the job doesn't have one.

I found this with an end-to-end run against a fresh Laravel 13 app, where a Go dispatched chain on its own queue never finished.

## What you need to do

Nothing. If you worked around this by running a Laravel worker on `default` just to finish chains, you can drop it once the jobs already queued there have drained.
