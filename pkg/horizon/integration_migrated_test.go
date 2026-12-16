//go:build integration

package horizon

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

func TestIntegrationReleasedJobIsPendingWithNoDelayOnceDue(t *testing.T) {
	ctx := context.Background()
	rdb := setupRedis(t)
	d := NewDriver(queue.NewRedisDriver(rdb, queue.RedisDriverConfig{LaravelVersion: queue.Laravel13}), rdb, Config{})
	require.NoError(t, queue.NewDispatcher(d).Dispatch(ctx, "Flaky", nil))

	raw, err := d.Pop(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, raw)
	require.NoError(t, d.Release(ctx, raw, time.Second))
	id := rdb.ZRange(ctx, "laravel_horizon:recent_jobs", 0, 0).Val()[0]
	assert.Equal(t, "1", rdb.HGet(ctx, "laravel_horizon:"+id, "delay").Val())

	time.Sleep(1100 * time.Millisecond)
	require.NoError(t, d.MigrateExpiredJobs(ctx, "default"))
	h := rdb.HGetAll(ctx, "laravel_horizon:"+id).Val()
	assert.Equal(t, "pending", h["status"])
	assert.Equal(t, "0", h["delay"])
}
