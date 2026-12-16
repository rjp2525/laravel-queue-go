package queue

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// memoryCache is a cache.Store in a map.
type memoryCache struct {
	mu     sync.Mutex
	values map[string]any
}

func newMemoryCache() *memoryCache { return &memoryCache{values: map[string]any{}} }

func (c *memoryCache) set(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v == nil {
		delete(c.values, key)
		return
	}
	c.values[key] = v
}

func (c *memoryCache) Get(_ context.Context, key string) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.values[key], nil
}

func (c *memoryCache) Put(_ context.Context, key string, v any, _ time.Duration) error {
	if n, ok := v.(int); ok {
		v = int64(n) // the real stores read integers back as int64
	}
	c.set(key, v)
	return nil
}

func (c *memoryCache) Increment(_ context.Context, key string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, _ := c.values[key].(int64)
	c.values[key] = n + 1
	return n + 1, nil
}

func (c *memoryCache) Forget(_ context.Context, key string) error {
	c.set(key, nil)
	return nil
}

func (c *memoryCache) ReleaseLock(_ context.Context, name, owner string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if owner == "" || c.values[name] == owner {
		delete(c.values, name)
	}
	return nil
}

// countingDriver hands out a job on every Pop and counts them.
type countingDriver struct {
	mockDriver
	pops atomic.Int32
}

func (d *countingDriver) Pop(_ context.Context, queue string) (*RawJob, error) {
	d.pops.Add(1)
	return reservedJob(1, ""), nil
}

func TestWorkerStopsOnQueueRestart(t *testing.T) {
	store := newMemoryCache()
	store.set("illuminate:queue:restart", int64(100))
	driver := &countingDriver{}
	worker := NewWorker(driver, WorkerOptions{Cache: store, Concurrency: 2})

	worker.Register(`App\Jobs\Flaky`, func(context.Context, *Job) error {
		if driver.pops.Load() >= 3 {
			store.set("illuminate:queue:restart", int64(200))
		}
		return nil
	})

	done := make(chan error, 1)
	go func() { done <- worker.Run(context.Background()) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not stop after queue:restart")
	}
	assert.GreaterOrEqual(t, driver.pops.Load(), int32(3))
}

func TestWorkerSkipsPausedQueue(t *testing.T) {
	for name, key := range map[string]string{
		"queue:pause":     "illuminate:queue:paused:redis:default",
		"Queue::pauseAll": "illuminate:queues:paused",
	} {
		t.Run(name, func(t *testing.T) {
			store := newMemoryCache()
			store.set(key, true)
			driver := &countingDriver{}
			worker := NewWorker(driver, WorkerOptions{Cache: store, Sleep: time.Millisecond, MaxJobs: 1})
			worker.RegisterDefault(func(context.Context, *Job) error { return nil })

			done := make(chan error, 1)
			go func() { done <- worker.Run(context.Background()) }()

			time.Sleep(50 * time.Millisecond)
			assert.Zero(t, driver.pops.Load(), "a paused queue is not popped")

			store.set(key, nil) // queue:resume
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("the worker did not resume")
			}
			assert.Equal(t, int32(1), driver.pops.Load())
		})
	}
}

func TestWorkerPausedQueueCountsAsEmpty(t *testing.T) {
	store := newMemoryCache()
	store.set("illuminate:queue:paused:redis:default", true)
	driver := &countingDriver{}

	worker := NewWorker(driver, WorkerOptions{Cache: store, StopOnEmpty: true})
	require.NoError(t, worker.Run(context.Background()))
	assert.Zero(t, driver.pops.Load())
}

func TestCachePrefix(t *testing.T) {
	assert.Equal(t, "my-shop-cache-", Laravel13.CachePrefix("My Shop"))
	assert.Equal(t, "laravel-cache-", LaravelAuto.CachePrefix(""))
	assert.Equal(t, "my_shop_cache_", Laravel11.CachePrefix("My Shop"))
	assert.Equal(t, "my_shop_database_", Laravel10.RedisPrefix("My Shop"))
}
