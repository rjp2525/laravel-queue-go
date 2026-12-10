# Interop runs

This is how I check that jobs survive the trip between every runtime that can share a Laravel queue on Redis. Each runtime dispatches the same set of jobs, every other runtime works them, and what the handlers saw has to match `expected/` exactly.

PHP payloads go between Laravel PHP, laravel-queue-go and [laravel-queue](https://github.com/rjp2525/laravel-queue-rs) for Rust. The jobs cover scalars, nested arrays (re-serialized and compared byte for byte), private and protected properties, enums, `SerializesModels`, `ShouldBeEncrypted`, a retry, a delay and a chain.

Native payloads go between Laravel Go, Laravel Rust, laravel-queue-go's `nativequeue` and laravel-queue for Rust. Those jobs cover scalars, nested JSON, a retry and a delay.

## Running it

You need PHP 8.3+, Composer, Go, Rust 1.99+ and Docker. You also need laravel-queue-rs checked out next to this repo.

```sh
./interop/setup.sh   # creates the Laravel and Laravel Rust apps, builds everything, starts Redis on 6391
./interop/run.sh
```

`PHP_RUNTIMES` and `NATIVE_RUNTIMES` pick a subset, for example `NATIVE_RUNTIMES="lgo gonative" ./interop/run.sh`.

The Go programs build against this checkout, so the run tests whatever branch you're on.
