# Jobs pushed by Horizon apps are read again

**Breaking:** no.

## What changed

When Laravel Horizon is installed, it pushes every job with `pushedAt` as a string, like `"1765812345.1234"`. The payload reader only accepted a number. So a Go worker failed every job from a Horizon app with "payload could not be parsed".

`pushedAt` is now read as a number or a numeric string.

## What you need to do

Nothing. If a Go worker sent Horizon jobs to `failed_jobs`, retry them with `php artisan queue:retry`.
