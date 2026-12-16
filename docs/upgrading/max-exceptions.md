# `maxExceptions` is enforced

**Breaking:** no. It only applies to workers given a cache through
`WorkerOptions.Cache`. Their jobs with `$maxExceptions` now fail after that
many exceptions, even with tries left, as they do in `queue:work`. Without a
cache nothing changes.

Stacked on `laravel-cache-restart-pause`, which adds the cache.

## What changed

The worker read `maxExceptions` from the payload and then ignored it. With a
cache it now does what `Worker::markJobAsFailedIfWillExceedMaxExceptions`
does when a handler returns an error:

- If `job-exceptions:{uuid}` is missing or zero it's set to 0 for a day.
- It's incremented. When the count reaches `maxExceptions` the key is
  deleted and the job fails, whatever its `maxTries` says.
- The count happens even when the attempts have run out, so a key may be
  left behind until it expires. Laravel does the same.

A release from middleware (`*middleware.ReleaseError`) isn't an exception
and isn't counted. A job that fails on timeout with `failOnTimeout` fails
right away, as before.

The key lives in the app's cache, so Go and PHP workers share the count.

Laravel 13's `countCrashesAsExceptions` isn't supported.

## What you need to do

Nothing if your workers have no cache or your jobs don't set
`$maxExceptions`.

If they do, check those jobs. One that used to be retried until `$tries` ran
out now fails at its `$maxExceptions`, which is what Laravel would have done
with it.
