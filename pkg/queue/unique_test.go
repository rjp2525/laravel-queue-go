package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lockKey = `laravel_unique_job:App\Jobs\Flaky:7`

// uniqueContext is the hidden context Laravel 13 dispatches a unique job with.
func uniqueContext(t *testing.T, owner string) string {
	t.Helper()
	hidden := map[string]string{
		"laravel_unique_job_cache_store": `s:8:"database";`,
		"laravel_unique_job_key":         fmt.Sprintf("s:%d:\"%s\";", len(lockKey), lockKey),
	}
	if owner != "" {
		hidden["laravel_unique_job_lock_owner"] = fmt.Sprintf("s:%d:\"%s\";", len(owner), owner)
	}
	b, err := json.Marshal(map[string]any{"data": []any{}, "hidden": hidden})
	require.NoError(t, err)
	return `,"illuminate:log:context":` + string(b)
}

func runUnique(t *testing.T, store *memoryCache, attempt int, extra string, opts WorkerOptions, h Handler, mw ...middleware.Middleware) *scriptedDriver {
	t.Helper()
	driver := &scriptedDriver{jobs: []*RawJob{reservedJob(attempt, extra)}}
	opts.StopOnEmpty, opts.Cache = true, store
	worker := NewWorker(driver, opts)
	worker.SetFailedProvider(&recordingFailedLogger{})
	worker.Use(mw...)
	worker.Register(`App\Jobs\Flaky`, h)
	require.NoError(t, worker.Run(context.Background()))
	return driver
}

func locked(store *memoryCache, owner string) {
	store.set(lockKey, owner)
}

func isLocked(store *memoryCache) bool {
	v, _ := store.Get(context.Background(), lockKey)
	return v != nil
}

func ok(context.Context, *Job) error { return nil }

func TestUniqueJobLockIsReleasedAfterSuccess(t *testing.T) {
	store := newMemoryCache()
	locked(store, "own-1")
	runUnique(t, store, 1, uniqueContext(t, "own-1"), WorkerOptions{}, ok)
	assert.False(t, isLocked(store))

	locked(store, "own-2")
	runUnique(t, store, 1, uniqueContext(t, "own-1"), WorkerOptions{}, ok)
	assert.True(t, isLocked(store), "a lock taken by a later dispatch is kept")

	runUnique(t, store, 1, uniqueContext(t, ""), WorkerOptions{}, ok)
	assert.False(t, isLocked(store), "without an owner (Laravel 11 and 12) the lock is forced")
}

func TestUniqueJobLockIsKeptUntilTheJobFails(t *testing.T) {
	store := newMemoryCache()
	locked(store, "own-1")
	boom := func(context.Context, *Job) error { return errors.New("boom") }

	runUnique(t, store, 1, uniqueContext(t, "own-1")+`,"maxTries":2`, WorkerOptions{}, boom)
	assert.True(t, isLocked(store), "kept while the job is retried")

	runUnique(t, store, 2, uniqueContext(t, "own-1")+`,"maxTries":2`, WorkerOptions{}, boom)
	assert.False(t, isLocked(store), "released when it fails")
}

func TestUniqueJobWithoutContextOrCacheIsLeftAlone(t *testing.T) {
	store := newMemoryCache()
	locked(store, "own-1")
	runUnique(t, store, 1, "", WorkerOptions{}, ok)
	assert.True(t, isLocked(store))
}

func TestUniqueUntilProcessingLockIsReleasedBeforeTheHandler(t *testing.T) {
	store := newMemoryCache()
	opts := WorkerOptions{UniqueUntilProcessing: []string{`App\Jobs\Flaky`}}
	var lockedWhileRunning bool
	h := func(context.Context, *Job) error {
		lockedWhileRunning = isLocked(store)
		return errors.New("boom")
	}

	locked(store, "own-1")
	runUnique(t, store, 1, uniqueContext(t, "own-1")+`,"maxTries":1`, opts, h)
	assert.False(t, lockedWhileRunning)

	locked(store, "own-2")
	runUnique(t, store, 1, uniqueContext(t, "own-1")+`,"maxTries":1`, opts, h)
	assert.True(t, isLocked(store), "failing doesn't release it again")
}

func TestUniqueUntilProcessingRetryWithoutOwnerKeepsLock(t *testing.T) {
	store := newMemoryCache()
	locked(store, "newer")
	runUnique(t, store, 2, uniqueContext(t, ""), WorkerOptions{UniqueUntilProcessing: []string{`App\Jobs\Flaky`}}, ok)
	assert.True(t, isLocked(store))
}

func TestUniqueUntilProcessingAndMiddleware(t *testing.T) {
	opts := WorkerOptions{UniqueUntilProcessing: []string{`App\Jobs\Flaky`}}
	release := func(context.Context, middleware.Job, func() error) error { return &middleware.ReleaseError{} }
	skip := func(context.Context, middleware.Job, func() error) error { return nil }

	store := newMemoryCache()
	locked(store, "own-1")
	runUnique(t, store, 1, uniqueContext(t, "own-1"), opts, ok, release)
	assert.True(t, isLocked(store), "a job released by middleware keeps its lock")

	runUnique(t, store, 1, uniqueContext(t, "own-1"), opts, ok, skip)
	assert.False(t, isLocked(store), "a job middleware drops loses it")
}
