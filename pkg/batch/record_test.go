package batch

import (
	"context"
	"database/sql/driver"
	"testing"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func batchRow(pending, failed int64, failedIDs, options string) []driver.Value {
	return []driver.Value{"b", "import", int64(3), pending, failed, failedIDs, options, nil, int64(1760000000), nil}
}

const callbackOptions = `a:3:{s:13:"allowFailures";b:0;s:4:"then";a:1:{i:0;O:47:"Laravel\SerializableClosure\SerializableClosure":1:{s:12:"serializable";s:0:"";}}s:5:"catch";a:0:{}}`

func TestRecordSuccessfulJobDecrementsAndForgetsTheJobsFailure(t *testing.T) {
	db, rec := dbtest.Open()
	repo, err := NewRepository(db, "", WithDialect(dialect.MySQL))
	require.NoError(t, err)

	rec.QueueRows(batchRowColumns, batchRow(2, 1, `["job-1","job-2"]`, ""))
	b, err := repo.RecordSuccessfulJob(context.Background(), "b", "job-1")
	require.NoError(t, err)

	assert.Equal(t, 1, b.PendingJobs)
	assert.Equal(t, 1, b.FailedJobs, "Laravel keeps failed_jobs when a failed job is retried")
	assert.Equal(t, []string{"job-2"}, b.FailedJobIDs)
	assert.False(t, b.Finished())

	calls := rec.Calls()
	require.Len(t, calls, 2)
	assert.Contains(t, calls[0].Query, "WHERE id = ? FOR UPDATE")
	assert.Equal(t, `UPDATE job_batches SET pending_jobs = pending_jobs - 1, failed_job_ids = ? WHERE id = ?`, calls[1].Query)
	assert.Equal(t, `["job-2"]`, calls[1].Args[0])
	assert.Equal(t, 1, rec.Committed)
}

func TestRecordSuccessfulJobFinishesTheBatchOnTheLastJob(t *testing.T) {
	db, rec := dbtest.Open()
	repo, err := NewRepository(db, "")
	require.NoError(t, err)

	rec.QueueRows(batchRowColumns, batchRow(1, 0, `["job-1"]`, ""))
	b, err := repo.RecordSuccessfulJob(context.Background(), "b", "job-1")
	require.NoError(t, err)

	assert.Zero(t, b.PendingJobs)
	assert.True(t, b.Finished())
	assert.Equal(t, `[]`, rec.Calls()[1].Args[0])
	finish := rec.Last()
	assert.Equal(t, `UPDATE job_batches SET finished_at = ? WHERE id = ?`, finish.Query)
	assert.IsType(t, int64(0), finish.Args[0])
}

func TestRecordFailedJobCancelsOnTheFirstFailure(t *testing.T) {
	db, rec := dbtest.Open()
	repo, err := NewRepository(db, "")
	require.NoError(t, err)

	rec.QueueRows(batchRowColumns, batchRow(3, 0, `[]`, callbackOptions))
	rec.QueueRows(batchRowColumns, []driver.Value{"b", "import", int64(3), int64(3), int64(1), `["job-1"]`, callbackOptions, int64(1760000100), int64(1760000000), int64(1760000100)})
	b, err := repo.RecordFailedJob(context.Background(), "b", "job-1")
	require.NoError(t, err)

	assert.Equal(t, 3, b.PendingJobs, "a failed job stays pending, as in Laravel")
	assert.Equal(t, 1, b.FailedJobs)
	assert.True(t, b.Cancelled())
	assert.True(t, b.Finished())
	assert.Contains(t, rec.Calls()[2].Query, "SET cancelled_at = ?, finished_at = ?")
}

func TestRecordFailedJobDoesNotCancel(t *testing.T) {
	cases := map[string]struct {
		failed  int64
		options string
	}{
		"batch allows failures": {0, laravelOptions},
		"not the first failure": {1, callbackOptions},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db, rec := dbtest.Open()
			repo, err := NewRepository(db, "")
			require.NoError(t, err)

			rec.QueueRows(batchRowColumns, batchRow(3, tc.failed, `[]`, tc.options))
			b, err := repo.RecordFailedJob(context.Background(), "b", "job-9")
			require.NoError(t, err)

			assert.False(t, b.Cancelled())
			assert.Equal(t, []string{"job-9"}, b.FailedJobIDs)
			assert.Len(t, rec.Calls(), 2)
		})
	}
}

func TestHasCallbacks(t *testing.T) {
	b := &Batch{Options: callbackOptions}
	assert.True(t, b.HasCallbacks("then"))
	assert.False(t, b.HasCallbacks("catch"), "empty list")
	assert.False(t, b.HasCallbacks("finally"), "absent")
	assert.False(t, (&Batch{}).HasCallbacks("then"))
}
