//go:build integration

package queue

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationWorkerReleasesUniqueLock(t *testing.T) {
	client := setupRedis(t)
	driver := newTestDriver(client)
	store := cache.NewRedisStore(client, client, testCachePrefix)
	ctx := context.Background()

	// A job as Laravel 13 dispatches it, with the lock it took.
	key := testCachePrefix + `laravel_unique_job:App\Jobs\Sync:1`
	require.NoError(t, client.Set(ctx, key, "owner-1", time.Hour).Err())
	p := NewPayload(`App\Jobs\Sync`, `O:13:"App\Jobs\Sync":0:{}`)
	p.LogContext = json.RawMessage(`{"data":[],"hidden":{` +
		`"laravel_unique_job_cache_store":"s:5:\"redis\";",` +
		`"laravel_unique_job_key":"s:34:\"laravel_unique_job:App\\Jobs\\Sync:1\";",` +
		`"laravel_unique_job_lock_owner":"s:7:\"owner-1\";"}}`)
	body, err := json.Marshal(p)
	require.NoError(t, err)
	_, err = driver.Push(ctx, "default", body)
	require.NoError(t, err)

	worker := NewWorker(driver, WorkerOptions{Cache: store, StopOnEmpty: true})
	worker.RegisterDefault(func(context.Context, *Job) error { return nil })
	require.NoError(t, worker.Run(ctx))

	assert.Zero(t, client.Exists(ctx, key).Val(), "the lock is released")
}
