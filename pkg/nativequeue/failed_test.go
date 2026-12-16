package nativequeue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbtest"
)

const failedID = "0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e6f"

func TestFailedJobsReplaceTheRowLikeTheFrameworks(t *testing.T) {
	db, rec := dbtest.Open()
	f := &FailedJobs{DB: db, Dialect: dialect.Postgres}
	job := &Job{ID: failedID, Queue: "mail", Payload: []byte(`{"id":"x"}`)}

	require.NoError(t, f.record(context.Background(), job, errors.New("boom")))

	calls := rec.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "DELETE FROM failed_jobs WHERE job_id = $1", calls[0].Query)
	assert.Equal(t, []any{failedID}, calls[0].Args)
	assert.Equal(t, "INSERT INTO failed_jobs (job_id, connection, queue, payload, error, failed_at) VALUES ($1, $2, $3, $4, $5, $6)", calls[1].Query)
	assert.Equal(t, []any{failedID, "redis", "mail", `{"id":"x"}`, "boom"}, calls[1].Args[:5])
	at, ok := calls[1].Args[5].(time.Time)
	require.True(t, ok)
	assert.Equal(t, time.UTC, at.Location())
	assert.WithinDuration(t, time.Now(), at, time.Minute)
}

func TestFailedJobsWriteSQLiteTimesAsLaravelGoDoes(t *testing.T) {
	db, rec := dbtest.Open()
	f := &FailedJobs{DB: db, Table: "lost_jobs", Connection: "jobs", Dialect: dialect.SQLite}

	require.NoError(t, f.record(context.Background(), &Job{Queue: "default"}, errors.New("unreadable")))

	insert := rec.Last()
	assert.Contains(t, insert.Query, "INSERT INTO lost_jobs ")
	_, err := uuid.Parse(insert.Args[0].(string))
	assert.NoError(t, err, "a job without a UUID gets a new one")
	assert.Equal(t, "jobs", insert.Args[1])
	at, err := time.Parse("2006-01-02 15:04:05.999999999", insert.Args[5].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), at, time.Minute)
}

func TestFailedJobsAreValidatedBeforeTheWorkerRuns(t *testing.T) {
	db, _ := dbtest.Open()
	for _, f := range []*FailedJobs{{}, {DB: db, Table: "failed_jobs; DROP TABLE users"}} {
		w := NewWorker(New(nil, 0), WorkerOptions{FailedJobs: f})
		assert.Error(t, w.Run(context.Background()))
	}
}
