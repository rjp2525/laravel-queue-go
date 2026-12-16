#!/bin/sh
# Builds the apps run.sh needs: a fresh Laravel app, a fresh Laravel Rust app,
# the Go programs and the Rust port runner. Needs php, composer, go and cargo.
set -e
cd "$(dirname "$0")"

if [ ! -d php-app ]; then
    composer create-project --no-interaction -q laravel/laravel php-app
    composer --working-dir=php-app require -q predis/predis
    cp -R php/app/. php-app/app/
    echo "Artisan::command('interop:dispatch {queue}', fn (string \$queue) => App\\Support\\Fixtures::dispatch(\$queue));" >> php-app/routes/console.php
    sed -i.bak -e 's/^QUEUE_CONNECTION=.*/QUEUE_CONNECTION=redis/' -e 's/^REDIS_CLIENT=.*/REDIS_CLIENT=predis/' \
        -e 's/^REDIS_PORT=.*/REDIS_PORT=6391/' -e 's/^CACHE_STORE=.*/CACHE_STORE=array/' php-app/.env
    php php-app/artisan migrate -q --force
    php php-app/artisan tinker --execute='App\Models\User::factory()->count(3)->sequence(fn ($s) => ["email" => "u".($s->index + 1)."@example.com"])->create();'
fi

if [ ! -d rust-app ]; then
    git clone -q --depth 1 https://github.com/laravel/rust rust-app
    mkdir -p rust-app/src/jobs
    cp rust/jobs.rs rust-app/src/jobs/mod.rs
    sed -i.bak 's/^pub mod http;/pub mod http;\npub mod jobs;/' rust-app/src/lib.rs
    cat >> rust-app/src/console/mod.rs <<'RS'

/// Dispatch the interop job set...
#[laravel::console::command("interop:dispatch")]
async fn interop_dispatch(queue: String) -> laravel::Result<()> {
    crate::jobs::dispatch(&queue).await
}

/// Dispatch the interop chain...
#[laravel::console::command("interop:dispatch-chain")]
async fn interop_dispatch_chain(queue: String) -> laravel::Result<()> {
    crate::jobs::dispatch_chain(&queue).await
}
RS
    sed -e 's#^REDIS_URL=.*#REDIS_URL=redis://127.0.0.1:6391#' -e 's/^QUEUE_CONNECTION=.*/QUEUE_CONNECTION=redis/' \
        -e 's/^CACHE_STORE=.*/CACHE_STORE=redis/' rust-app/.env.example > rust-app/.env
fi

(cd rust-app && cargo build -q)
(cd rs-port && cargo build -q)
(cd go-php && go build -o gophp .)
(cd go-native && go build -o gonative .)
(cd lgo-app && go build -o lgoapp .)

docker inspect lqgo-interop-redis >/dev/null 2>&1 || docker run -d --name lqgo-interop-redis -p 127.0.0.1:6391:6379 redis:7-alpine >/dev/null
docker start lqgo-interop-redis >/dev/null
