//go:build integration

package queue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/cache"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationWorkerEnforcesMaxExceptions(t *testing.T) {
	client := setupRedis(t)
	driver := newTestDriver(client)
	store := cache.NewRedisStore(client, nil, "test_laravel-cache-")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	require.NoError(t, NewDispatcher(driver).Dispatch(ctx, `App\Jobs\Boom`, nil, WithMaxTries(5), WithMaxExceptions(2)))

	var runs atomic.Int32
	failed := make(chan string, 1)
	worker := NewWorker(driver, WorkerOptions{Cache: store, Sleep: 10 * time.Millisecond})
	worker.Register(`App\Jobs\Boom`, func(context.Context, *Job) error {
		runs.Add(1)
		return errors.New("boom")
	})
	worker.On(events.JobFailed, func(e events.Event) {
		failed <- e.JobUUID
		worker.Stop()
	})
	require.NoError(t, worker.Run(ctx))

	uuid := <-failed
	assert.Equal(t, int32(2), runs.Load(), "failed at the second exception with three tries left")
	assert.Zero(t, client.Exists(ctx, "test_laravel-cache-job-exceptions:"+uuid).Val(), "the counter is cleared")
}
