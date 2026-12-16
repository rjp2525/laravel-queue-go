//go:build integration

package queue

import (
	"context"
	"testing"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCachePrefix = "test_laravel-cache-"

func TestIntegrationWorkerRestartAndPause(t *testing.T) {
	client := setupRedis(t)
	driver := newTestDriver(client)
	store := cache.NewRedisStore(client, nil, testCachePrefix)
	ctx := context.Background()

	// What "queue:pause redis:default" writes.
	require.NoError(t, client.Set(ctx, testCachePrefix+"illuminate:queue:paused:redis:default", "b:1;", 0).Err())
	require.NoError(t, client.Set(ctx, testCachePrefix+"illuminate:queue:restart", "1734300000", 0).Err())
	_, err := driver.Push(ctx, "default", testPayload(t, `App\Jobs\TestJob`))
	require.NoError(t, err)

	processed := make(chan struct{}, 1)
	worker := NewWorker(driver, WorkerOptions{Cache: store, Sleep: 10 * time.Millisecond})
	worker.RegisterDefault(func(context.Context, *Job) error {
		processed <- struct{}{}
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()

	select {
	case <-processed:
		t.Fatal("a job was taken from a paused queue")
	case <-time.After(200 * time.Millisecond):
	}

	// queue:resume
	require.NoError(t, client.Del(ctx, testCachePrefix+"illuminate:queue:paused:redis:default").Err())
	select {
	case <-processed:
	case <-time.After(5 * time.Second):
		t.Fatal("the job was not processed after queue:resume")
	}

	// queue:restart
	require.NoError(t, client.Set(ctx, testCachePrefix+"illuminate:queue:restart", "1734300099", 0).Err())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not stop after queue:restart")
	}

	size, err := driver.Size(ctx, "default")
	require.NoError(t, err)
	assert.Zero(t, size)
}
