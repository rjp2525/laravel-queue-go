#!/bin/sh
# Every runtime dispatches the same jobs to every other runtime, and each run
# must record exactly what expected/ holds. Run setup.sh first.
cd "$(dirname "$0")"
mkdir -p out
r() { docker exec lqgo-interop-redis redis-cli "$@"; }
export APP_KEY="$(grep ^APP_KEY= php-app/.env | cut -d= -f2-)"
port=./rs-port/target/debug/rs-port-interop
rustapp() { (cd rust-app && ./target/debug/laravel-rust-skeleton "$@" >/dev/null 2>&1); }
fail=0

# Workers run twice so the delayed and retried jobs come due.
twice() { "$@"; sleep 3; "$@"; sleep 3; }

dispatch() {
    case $1 in
        php) php php-app/artisan interop:dispatch "$2" ;;
        go) ./go-php/gophp produce "$2" ;;
        rs) $port php-dispatch "$2" ;;
        lgo) ./lgo-app/lgoapp dispatch "$2" ;;
        lgo-chain) ./lgo-app/lgoapp dispatch-chain "$2" ;;
        gonative) ./go-native/gonative dispatch "$2" ;;
        lrust) rustapp interop:dispatch "$2" ;;
        lrust-chain) rustapp interop:dispatch-chain "$2" ;;
        rsnative) $port native-dispatch "$2" ;;
    esac
}

work() {
    case $1 in
        php) twice php php-app/artisan queue:work --queue="$2" --stop-when-empty --sleep=1 -q ;;
        go) twice ./go-php/gophp consume "$2" ;;
        rs) twice $port php-work "$2" ;;
        lgo) twice ./lgo-app/lgoapp work "$2" 2>/dev/null ;;
        gonative) ./go-native/gonative work "$2" ;;
        gonative-one) ./go-native/gonative work-one "$2" ;;
        lrust) twice rustapp queue:work --queue="$2" --stop-when-empty --sleep=1 ;;
        rsnative) $port native-work "$2" ;;
        rsnative-one) $port native-work-one "$2" ;;
    esac
}

matrix() {
    expected=$1 key=$2
    shift 2
    for from in "$@"; do
        for to in "$@"; do
            r flushdb >/dev/null
            dispatch "$from" "$from-to-$to"
            work "$to" "$from-to-$to"
            r lrange "$key" 0 -1 > "out/$from-to-$to.jsonl"
            python3 -I compare.py "$expected" "out/$from-to-$to.jsonl" "$from -> $to" || fail=1
        done
    done
}

echo "PHP payloads (Laravel PHP, laravel-queue-go, laravel-queue for Rust)"
matrix expected/php.jsonl laravel-database-interop:results ${PHP_RUNTIMES:-php go rs}
echo "Native payloads (Laravel Go, laravel-queue-go, Laravel Rust, laravel-queue for Rust)"
matrix expected/native.jsonl interop:native ${NATIVE_RUNTIMES:-lgo gonative lrust rsnative}
echo "Native chains (a Laravel Go or Laravel Rust chain, continued by laravel-queue-go or laravel-queue for Rust)"
for from in lgo lrust; do
    for ours in gonative rsnative; do
        # Ours runs the whole chain, then only its first job and the framework runs the rest.
        for then in "" "$from"; do
            q="$from-chain-$ours${then:+-$then}"
            r flushdb >/dev/null
            dispatch "$from-chain" "$q"
            if [ -n "$then" ]; then work "$ours-one" "$q"; work "$then" "$q"; else work "$ours" "$q"; fi
            r lrange interop:native 0 -1 > "out/$q.jsonl"
            python3 -I compare.py expected/chain.jsonl "out/$q.jsonl" "$from chain -> $ours${then:+ -> $then}" || fail=1
        done
    done
done
exit $fail
