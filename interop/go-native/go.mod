module interop/gonative

go 1.26.1

require (
	github.com/redis/go-redis/v9 v9.23.0
	github.com/rjp2525/laravel-queue-go/v2 v2.0.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
)

replace github.com/rjp2525/laravel-queue-go/v2 => ../..
