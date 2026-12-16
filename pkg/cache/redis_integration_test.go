//go:build integration

package cache

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

func setupRedis(t *testing.T) (values, locks *redis.Client) {
	t.Helper()
	ctx := context.Background()
	container, err := tcredis.Run(ctx, "redis:7-alpine")
	require.NoError(t, err)
	t.Cleanup(func() { container.Terminate(ctx) })
	endpoint, err := container.Endpoint(ctx, "")
	require.NoError(t, err)
	values = redis.NewClient(&redis.Options{Addr: endpoint, DB: 1})
	locks = redis.NewClient(&redis.Options{Addr: endpoint})
	t.Cleanup(func() { values.Close(); locks.Close() })
	return values, locks
}

const prefix = "laravel-database-laravel-cache-"

func TestIntegrationRedisStoreReadsLaravelValues(t *testing.T) {
	values, locks := setupRedis(t)
	s := NewRedisStore(values, locks, prefix)
	ctx := context.Background()

	// What queue:restart and queue:pause write.
	require.NoError(t, values.Set(ctx, prefix+"illuminate:queue:restart", "1734300000", 0).Err())
	require.NoError(t, values.Set(ctx, prefix+"illuminate:queue:paused:redis:default", "b:1;", 0).Err())

	v, err := s.Get(ctx, "illuminate:queue:restart")
	require.NoError(t, err)
	assert.Equal(t, int64(1734300000), v)

	v, err = s.Get(ctx, "illuminate:queue:paused:redis:default")
	require.NoError(t, err)
	assert.Equal(t, true, v)

	v, err = s.Get(ctx, "missing")
	require.NoError(t, err)
	assert.Nil(t, v)
}

func TestIntegrationRedisStorePutIncrementForget(t *testing.T) {
	values, locks := setupRedis(t)
	s := NewRedisStore(values, locks, prefix)
	ctx := context.Background()

	require.NoError(t, s.Put(ctx, "job-exceptions:u-1", 0, 24*time.Hour))
	raw, err := values.Get(ctx, prefix+"job-exceptions:u-1").Result()
	require.NoError(t, err)
	assert.Equal(t, "0", raw, "numbers are stored unserialized, so INCRBY works on them")
	ttl, err := values.TTL(ctx, prefix+"job-exceptions:u-1").Result()
	require.NoError(t, err)
	assert.InDelta(t, 24*time.Hour, ttl, float64(5*time.Second))

	n, err := s.Increment(ctx, "job-exceptions:u-1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	require.NoError(t, s.Put(ctx, "flag", true, time.Minute))
	raw, err = values.Get(ctx, prefix+"flag").Result()
	require.NoError(t, err)
	assert.Equal(t, "b:1;", raw)

	require.NoError(t, s.Forget(ctx, "job-exceptions:u-1"))
	assert.Zero(t, values.Exists(ctx, prefix+"job-exceptions:u-1").Val())
}

func TestIntegrationRedisStoreReleaseLock(t *testing.T) {
	values, locks := setupRedis(t)
	s := NewRedisStore(values, locks, prefix)
	ctx := context.Background()
	key := prefix + "laravel_unique_job:App\\Jobs\\Sync:1"

	require.NoError(t, locks.Set(ctx, key, "owner-a", 0).Err())

	require.NoError(t, s.ReleaseLock(ctx, "laravel_unique_job:App\\Jobs\\Sync:1", "owner-b"))
	assert.Equal(t, int64(1), locks.Exists(ctx, key).Val(), "another owner's lock is kept")

	require.NoError(t, s.ReleaseLock(ctx, "laravel_unique_job:App\\Jobs\\Sync:1", "owner-a"))
	assert.Zero(t, locks.Exists(ctx, key).Val())

	require.NoError(t, locks.Set(ctx, key, "owner-a", 0).Err())
	require.NoError(t, s.ReleaseLock(ctx, "laravel_unique_job:App\\Jobs\\Sync:1", ""))
	assert.Zero(t, locks.Exists(ctx, key).Val(), "no owner forces the release")
}
