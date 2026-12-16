package queue

import (
	"context"
	"errors"
	"testing"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runFlaky(t *testing.T, store *memoryCache, attempt int, extra string, err error) (*scriptedDriver, *recordingFailedLogger) {
	t.Helper()
	driver := &scriptedDriver{jobs: []*RawJob{reservedJob(attempt, extra)}}
	failedLog := &recordingFailedLogger{}
	worker := NewWorker(driver, WorkerOptions{StopOnEmpty: true, Cache: store})
	worker.SetFailedProvider(failedLog)
	worker.Register(`App\Jobs\Flaky`, func(context.Context, *Job) error { return err })
	require.NoError(t, worker.Run(context.Background()))
	return driver, failedLog
}

func TestWorkerFailsJobAtMaxExceptions(t *testing.T) {
	store := newMemoryCache()
	boom := errors.New("boom")
	extra := `,"maxTries":5,"maxExceptions":2`

	driver, failedLog := runFlaky(t, store, 1, extra, boom)
	assert.Len(t, driver.released, 1, "the first exception is retried")
	assert.Empty(t, failedLog.records)
	v, _ := store.Get(context.Background(), "job-exceptions:u-1")
	assert.Equal(t, int64(1), v)

	driver, failedLog = runFlaky(t, store, 2, extra, boom)
	assert.Empty(t, driver.released)
	assert.Equal(t, 1, driver.deleted)
	require.Len(t, failedLog.records, 1, "the second fails the job with tries left")
	v, _ = store.Get(context.Background(), "job-exceptions:u-1")
	assert.Nil(t, v, "the counter is cleared when the job fails")
}

func TestWorkerMaxExceptionsIgnoresReleases(t *testing.T) {
	store := newMemoryCache()
	extra := `,"maxTries":5,"maxExceptions":1`

	driver, failedLog := runFlaky(t, store, 1, extra, &middleware.ReleaseError{})
	assert.Len(t, driver.released, 1)
	assert.Empty(t, failedLog.records)
	assert.Empty(t, store.values, "a release is not an exception")
}

func TestWorkerMaxExceptionsNeedsCacheAndPayload(t *testing.T) {
	boom := errors.New("boom")

	driver, _ := runFlaky(t, newMemoryCache(), 1, `,"maxTries":5`, boom)
	assert.Len(t, driver.released, 1, "no maxExceptions")

	driver = &scriptedDriver{jobs: []*RawJob{reservedJob(1, `,"maxTries":5,"maxExceptions":1`)}}
	worker := NewWorker(driver, WorkerOptions{StopOnEmpty: true})
	worker.Register(`App\Jobs\Flaky`, func(context.Context, *Job) error { return boom })
	require.NoError(t, worker.Run(context.Background()))
	assert.Len(t, driver.released, 1, "no cache")
}

func TestWorkerCountsExceptionWhenTriesRunOut(t *testing.T) {
	store := newMemoryCache()

	_, failedLog := runFlaky(t, store, 1, `,"maxTries":1,"maxExceptions":3`, errors.New("boom"))
	require.Len(t, failedLog.records, 1)
	v, _ := store.Get(context.Background(), "job-exceptions:u-1")
	assert.Equal(t, int64(1), v, "Laravel counts it too and lets the key expire")
}
