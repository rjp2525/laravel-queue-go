# Interop runs

This is how I check that jobs survive the trip between every runtime that can share a Laravel queue on Redis. Each runtime dispatches the same set of jobs, every other runtime works them. What the handlers saw has to match `expected/` exactly.

PHP payloads go between Laravel PHP, laravel-queue-go and [laravel-queue](https://github.com/rjp2525/laravel-queue-rs) for Rust. The jobs cover scalars, nested arrays (re-serialized and compared byte for byte), private and protected properties, enums, `SerializesModels`, `ShouldBeEncrypted`, a retry, a delay and a chain.

Native payloads go between Laravel Go, Laravel Rust, laravel-queue-go's `nativequeue` and laravel-queue for Rust. Those jobs cover scalars, nested JSON, a retry and a delay.

Native chains come last. Laravel Go and Laravel Rust can't read each other's chains, so each one dispatches a three-job chain and both ports work it. First a port runs the whole chain. Then a port runs only the first job and the framework that dispatched the chain runs the rest.

## Running it

You need PHP 8.3+, Composer, Go, Rust 1.99+ and Docker.

```sh
./interop/setup.sh   # creates the Laravel and Laravel Rust apps, builds everything, starts Redis on 6391
./interop/run.sh
```

`PHP_RUNTIMES` and `NATIVE_RUNTIMES` pick a subset, for example `NATIVE_RUNTIMES="lgo gonative" ./interop/run.sh`.

The Go programs build against this checkout, so the run tests whatever branch you're on.
