package cache

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

// luaReleaseLock is LuaScripts::releaseLock.
var luaReleaseLock = redis.NewScript(`
if redis.call("get",KEYS[1]) == ARGV[1] then
    return redis.call("del",KEYS[1])
else
    return 0
end
`)

// RedisStore is Laravel's "redis" cache store.
type RedisStore struct {
	client redis.Cmdable
	locks  redis.Cmdable
	prefix string
}

// NewRedisStore returns a store on client, the connection Laravel keeps cache
// values on ("cache", which uses REDIS_CACHE_DB, 1 by default), and locks,
// the one it keeps locks on ("default", so REDIS_DB). locks may be nil to
// use client for both.
//
// prefix is the Redis prefix followed by the cache prefix, which is
// "laravel-database-laravel-cache-" for a Laravel 12 or 13 app called
// "Laravel":
//
//	php artisan tinker --execute="echo config('database.redis.options.prefix').config('cache.prefix');"
func NewRedisStore(client, locks redis.Cmdable, prefix string) *RedisStore {
	if locks == nil {
		locks = client
	}
	return &RedisStore{client: client, locks: locks, prefix: prefix}
}

func (s *RedisStore) Get(ctx context.Context, key string) (any, error) {
	v, err := s.client.Get(ctx, s.prefix+key).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Numbers are stored as they are, everything else serialized.
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return f, nil
	}
	return phpserialize.Decode(v)
}

func (s *RedisStore) Put(ctx context.Context, key string, value any, ttl time.Duration) error {
	v, err := phpserialize.Encode(value)
	if err != nil {
		return err
	}
	if strings.HasPrefix(v, "i:") || strings.HasPrefix(v, "d:") {
		v = v[2 : len(v)-1]
	}
	return s.client.SetEx(ctx, s.prefix+key, v, max(time.Second, ttl.Truncate(time.Second))).Err()
}

func (s *RedisStore) Increment(ctx context.Context, key string) (int64, error) {
	return s.client.IncrBy(ctx, s.prefix+key, 1).Result()
}

func (s *RedisStore) Forget(ctx context.Context, key string) error {
	return s.client.Del(ctx, s.prefix+key).Err()
}

func (s *RedisStore) ReleaseLock(ctx context.Context, name, owner string) error {
	if owner == "" {
		return s.locks.Del(ctx, s.prefix+name).Err()
	}
	return luaReleaseLock.Run(ctx, s.locks, []string{s.prefix + name}, owner).Err()
}
