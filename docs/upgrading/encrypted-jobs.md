# Encrypted jobs (`ShouldBeEncrypted`)

**Breaking:** no. This is new. Nothing changes unless you opt in.

## What changed

Laravel encrypts the `data.command` of a job that implements
`ShouldBeEncrypted` with the app's `Encrypter`. Go couldn't read those jobs
before. A handler got the job with no data at all.

- `queue.NewEncrypter(key, cipher string, previousKeys ...string)` builds an
  encrypter from your `APP_KEY` (raw or `base64:`), the cipher in
  `config('app.cipher')` and any `APP_PREVIOUS_KEYS`. It supports the four
  ciphers Laravel does: `AES-128-CBC`, `AES-256-CBC`, `AES-128-GCM` and
  `AES-256-GCM`.
- `WorkerOptions.Encrypter` makes the worker decrypt encrypted commands before
  your handler runs. Like Laravel, a command that isn't a serialized object is
  treated as encrypted. The current key is tried first, then the previous
  ones.
- `queue.WithEncrypter(enc)` makes a dispatcher encrypt every command it
  writes, so a PHP worker reads them like any other `ShouldBeEncrypted` job.
  Chained jobs inside the command stay plain, as they do in Laravel.
- `config.Config` has `AppKey` and `AppPreviousKeys`, read from `APP_KEY` and
  `APP_PREVIOUS_KEYS`.

## What you need to do

Nothing, unless you consume or dispatch encrypted jobs.

If you dropped `ShouldBeEncrypted` from jobs so Go could read them, you can
put it back. Then give the worker your key:

```go
cfg := config.FromEnv()
enc, err := queue.NewEncrypter(cfg.AppKey, "AES-256-CBC", cfg.AppPreviousKeys...)
if err != nil {
    log.Fatal(err)
}

worker := mgr.Worker(queue.WorkerOptions{Queue: "default", Encrypter: enc})
```

To dispatch encrypted jobs, use a dispatcher of its own:

```go
d := queue.NewDispatcher(driver, queue.WithEncrypter(enc))
```

A job that no key can decrypt (a wrong key or a tampered payload) is failed
and written to `failed_jobs` with its payload intact. Fix the key and retry it
with `queue:retry`.
