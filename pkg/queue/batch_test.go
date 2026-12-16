package queue

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/batch"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var batchColumns = []string{"id", "name", "total_jobs", "pending_jobs", "failed_jobs", "failed_job_ids", "options", "cancelled_at", "created_at", "finished_at"}

const batchedJobBody = `{"uuid":"u-1","displayName":"App\\Jobs\\Import","job":"Illuminate\\Queue\\CallQueuedHandler@call","maxTries":1,"data":{"commandName":"App\\Jobs\\Import","command":"O:15:\"App\\Jobs\\Import\":1:{s:7:\"batchId\";s:2:\"b1\";}"},"attempts":1}`

func runBatched(t *testing.T, handlerErr error, rows ...[]driver.Value) (*ctxAwareDriver, *dbtest.Recorder) {
	t.Helper()
	db, rec := dbtest.Open()
	for _, row := range rows {
		rec.QueueRows(batchColumns, row)
	}
	repo, err := batch.NewRepository(db, "")
	require.NoError(t, err)

	d := &ctxAwareDriver{jobs: []*RawJob{{Body: batchedJobBody, Queue: "default"}}}
	w := NewWorker(d, WorkerOptions{StopOnEmpty: true, Batches: repo})
	w.Register(`App\Jobs\Import`, func(context.Context, *Job) error { return handlerErr })
	require.NoError(t, w.Run(context.Background()))
	return d, rec
}

func TestWorkerRecordsSuccessfulBatchedJob(t *testing.T) {
	d, rec := runBatched(t, nil, []driver.Value{"b1", "import", int64(2), int64(2), int64(0), `[]`, "", nil, int64(1), nil})

	assert.Equal(t, 1, d.deleted)
	calls := rec.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "b1", calls[0].Args[0])
	assert.Contains(t, calls[1].Query, "pending_jobs = pending_jobs - 1")
}

func TestWorkerRecordsFailedBatchedJobAndCancelsTheBatch(t *testing.T) {
	d, rec := runBatched(t, errors.New("boom"),
		[]driver.Value{"b1", "import", int64(2), int64(2), int64(0), `[]`, "", nil, int64(1), nil},
		[]driver.Value{"b1", "import", int64(2), int64(2), int64(1), `["u-1"]`, "", int64(5), int64(1), int64(5)},
	)

	assert.Equal(t, 1, d.deleted)
	calls := rec.Calls()
	require.Len(t, calls, 4)
	assert.Contains(t, calls[1].Query, "failed_jobs = failed_jobs + 1")
	assert.Equal(t, `["u-1"]`, calls[1].Args[0])
	assert.Contains(t, calls[2].Query, "cancelled_at = ?")
}

func TestWorkerIgnoresDeletedBatch(t *testing.T) {
	d, rec := runBatched(t, nil)

	assert.Equal(t, 1, d.deleted)
	assert.Zero(t, d.released)
	assert.Equal(t, 1, rec.RolledBack)
}

func TestMissedCallbacks(t *testing.T) {
	const allCallbacks = `a:6:{s:13:"allowFailures";b:1;s:8:"progress";a:1:{i:0;i:1;}s:4:"then";a:1:{i:0;i:1;}s:5:"catch";a:1:{i:0;i:1;}s:7:"finally";a:1:{i:0;i:1;}s:7:"failure";a:1:{i:0;i:1;}}`

	assert.Equal(t, []string{"progress"}, missedCallbacks(&batch.Batch{PendingJobs: 2, Options: allCallbacks}, false))
	assert.Equal(t, []string{"progress", "then", "finally"}, missedCallbacks(&batch.Batch{Options: allCallbacks}, false))
	assert.Equal(t, []string{"progress", "failure", "catch", "finally"}, missedCallbacks(&batch.Batch{PendingJobs: 1, FailedJobs: 1, Options: allCallbacks}, true))
	assert.Empty(t, missedCallbacks(&batch.Batch{PendingJobs: 3, FailedJobs: 2}, true))
}
