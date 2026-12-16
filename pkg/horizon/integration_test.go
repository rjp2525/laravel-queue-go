//go:build integration

package horizon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

func setupRedis(t *testing.T) *redis.Client {
	t.Helper()
	ctx := context.Background()
	container, err := tcredis.Run(ctx, "redis:7-alpine")
	require.NoError(t, err)
	t.Cleanup(func() { container.Terminate(ctx) })
	endpoint, err := container.Endpoint(ctx, "")
	require.NoError(t, err)
	client := redis.NewClient(&redis.Options{Addr: endpoint})
	t.Cleanup(func() { client.Close() })
	return client
}

func TestIntegrationLifecycle(t *testing.T) {
	ctx := context.Background()
	rdb := setupRedis(t)
	d := NewDriver(queue.NewRedisDriver(rdb, queue.RedisDriverConfig{LaravelVersion: queue.Laravel13}), rdb, Config{})
	require.NoError(t, rdb.SAdd(ctx, "laravel_horizon:monitoring", "ok").Err())

	disp := queue.NewDispatcher(d)
	require.NoError(t, disp.Dispatch(ctx, "Ok", nil, queue.WithTags("ok")))
	require.NoError(t, disp.Dispatch(ctx, "Boom", nil, queue.WithMaxTries(1), queue.WithTags("boom")))
	require.NoError(t, disp.Dispatch(ctx, "Flaky", nil, queue.WithMaxTries(2)))

	pending, err := rdb.ZCard(ctx, "laravel_horizon:pending_jobs").Result()
	require.NoError(t, err)
	assert.EqualValues(t, 3, pending)
	ids, err := rdb.ZRange(ctx, "laravel_horizon:recent_jobs", 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, ids, 3)
	h, err := rdb.HGetAll(ctx, "laravel_horizon:"+ids[0]).Result()
	require.NoError(t, err)
	assert.Equal(t, "pending", h["status"])
	assert.Equal(t, "redis", h["connection"])
	assert.Contains(t, h["payload"], `"type":"job"`)
	assert.EqualValues(t, 1, rdb.ZCard(ctx, "laravel_horizon:ok").Val(), "monitored tag stored on push")

	m := queue.NewManager(d)
	d.Listen(m)
	m.Register("Ok", func(context.Context, *queue.Job) error { return nil })
	m.Register("Boom", func(context.Context, *queue.Job) error { return errors.New("boom") })
	m.Register("Flaky", func(_ context.Context, j *queue.Job) error {
		if j.Attempts() < 2 {
			return errors.New("flaky")
		}
		return nil
	})
	w := m.Worker(queue.WorkerOptions{Sleep: 50 * time.Millisecond, MaxTime: 3})
	require.NoError(t, w.Run(ctx))

	status := map[string]string{}
	for _, id := range ids {
		h, err := rdb.HGetAll(ctx, "laravel_horizon:"+id).Result()
		require.NoError(t, err)
		status[h["name"]] = h["status"]
		assert.NotEmpty(t, h["reserved_at"], h["name"])
		if h["name"] == "Boom" {
			assert.Equal(t, "boom", h["exception"])
			assert.NotEmpty(t, h["failed_at"])
		}
		if h["name"] == "Flaky" {
			assert.Equal(t, "0", h["delay"])
		}
	}
	assert.Equal(t, map[string]string{"Ok": "completed", "Boom": "failed", "Flaky": "completed"}, status)

	assert.EqualValues(t, 0, rdb.ZCard(ctx, "laravel_horizon:pending_jobs").Val())
	assert.EqualValues(t, 2, rdb.ZCard(ctx, "laravel_horizon:completed_jobs").Val())
	assert.EqualValues(t, 1, rdb.ZCard(ctx, "laravel_horizon:failed_jobs").Val())
	assert.EqualValues(t, 1, rdb.ZCard(ctx, "laravel_horizon:recent_failed_jobs").Val())
	assert.EqualValues(t, 1, rdb.ZCard(ctx, "laravel_horizon:failed:boom").Val())
	assert.EqualValues(t, 1, rdb.ZCard(ctx, "laravel_horizon:monitored_jobs").Val())

	assert.Equal(t, []string{"laravel_horizon:queue:default"}, rdb.SMembers(ctx, "laravel_horizon:measured_queues").Val())
	assert.ElementsMatch(t, []string{"laravel_horizon:job:Ok", "laravel_horizon:job:Flaky"}, rdb.SMembers(ctx, "laravel_horizon:measured_jobs").Val())
	assert.Equal(t, "2", rdb.HGet(ctx, "laravel_horizon:queue:default", "throughput").Val())
	assert.NotEmpty(t, rdb.HGet(ctx, "laravel_horizon:queue:default", "runtime").Val())
}
