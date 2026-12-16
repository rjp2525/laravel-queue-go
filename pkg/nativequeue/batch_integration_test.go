//go:build integration

package nativequeue

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
)

// The tables as Laravel Go's queue.CreateTables and Laravel Rust's
// queue::tables! create them on PostgreSQL.
const batchTables = `
CREATE TABLE job_batches (id varchar(36) PRIMARY KEY, name varchar(255), total_jobs integer NOT NULL, pending_jobs integer NOT NULL,
	failed_jobs integer NOT NULL, options text NOT NULL, created_at timestamp(6) NOT NULL, cancelled_at timestamp(6), finished_at timestamp(6));
CREATE TABLE job_batch_jobs (batch_id varchar(36) NOT NULL, job_id varchar(36) NOT NULL, status varchar(16) NOT NULL, PRIMARY KEY (batch_id, job_id));`

func setupBatches(t *testing.T) (*sql.DB, *Batches) {
	t.Helper()
	ctx := context.Background()
	container, err := tcpostgres.Run(ctx, "postgres:17-alpine", tcpostgres.WithDatabase("app"), tcpostgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { container.Terminate(ctx) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.ExecContext(ctx, batchTables)
	require.NoError(t, err)
	batches, err := NewBatches(db, "", "", dialect.Auto)
	require.NoError(t, err)

	return db, batches
}

// chainWithBatch is a job A whose chain goes on to a batch of jobs and then
// D, in the shape of Laravel Go (job links {"job":{...}} and callbacks
// {"id","job","data"}) or Laravel Rust (flat links and {"callback","data"}).
func chainWithBatch(rust bool, members []string, options string) string {
	link := func(id, job string) string { return `{"job":{"id":"` + id + `","job":"` + job + `","data":null}}` }
	if rust {
		link = func(id, job string) string { return `{"id":"` + id + `","job":"` + job + `","data":null}` }
		options = strings.ReplaceAll(options, `"job":`, `"callback":`)
	}
	jobs := make([]string, len(members))
	for i, job := range members {
		jobs[i] = `{"jobs":[` + link("m"+string(rune('0'+i)), job) + `]}`
	}

	return `{"version":1,"id":"a","job":"app.A","data":{},"dispatched_at":1,"chain":{"jobs":[` +
		`{"batch":{"id":"batch-1","jobs":[` + strings.Join(jobs, ",") + `],"options":` + options + `}},` + link("d", "app.D") + `]}}`
}

type batchRow struct {
	pending, failed     int
	cancelled, finished bool
	statuses            string
	options             string
}

func readBatch(t *testing.T, db *sql.DB) batchRow {
	t.Helper()
	var r batchRow
	require.NoError(t, db.QueryRow(`SELECT pending_jobs, failed_jobs, cancelled_at IS NOT NULL, finished_at IS NOT NULL, options FROM job_batches WHERE id = 'batch-1'`).
		Scan(&r.pending, &r.failed, &r.cancelled, &r.finished, &r.options))
	require.NoError(t, db.QueryRow(`SELECT string_agg(status, ',' ORDER BY job_id) FROM job_batch_jobs WHERE batch_id = 'batch-1'`).Scan(&r.statuses))

	return r
}

func batchWorker(t *testing.T, q *Queue, batches *Batches, ran chan<- string) *Worker {
	t.Helper()
	w := NewWorker(q, WorkerOptions{Queues: []string{"default"}, Batches: batches})
	for _, job := range []string{"app.A", "app.B", "app.C", "app.D"} {
		w.Register(job, func(_ context.Context, j *Job) error { ran <- j.Name; return nil })
	}
	w.Register("app.Boom", func(context.Context, *Job) error { ran <- "app.Boom"; return assert.AnError })
	w.RegisterCallback("app.Done", func(_ context.Context, call *Call) error {
		entry := call.Method
		if call.Err != nil {
			entry += ":" + call.Err.Error()
		}
		require.NotNil(t, call.Batch)
		ran <- entry
		return nil
	})

	return w
}

func expectRuns(t *testing.T, ran <-chan string, want ...string) {
	t.Helper()
	for _, w := range want {
		select {
		case got := <-ran:
			assert.Equal(t, w, got)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s didn't run", w)
		}
	}
	select {
	case got := <-ran:
		t.Fatalf("%s ran too", got)
	case <-time.After(1500 * time.Millisecond):
	}
}

func TestIntegrationWorkerRunsABatchInAChainAndContinuesAfterIt(t *testing.T) {
	for name, rust := range map[string]bool{"go": false, "rust": true} {
		t.Run(name, func(t *testing.T) {
			client := setupRedis(t)
			db, batches := setupBatches(t)
			ctx := context.Background()
			runs := make(chan string, 16)
			w := batchWorker(t, New(client, time.Second), batches, runs)
			stored := chainWithBatch(rust, []string{"app.B", "app.C"}, `{"then":[{"job":"app.Done","data":null}],"finally":[{"job":"app.Done","data":null}]}`)
			require.NoError(t, ran(push.Run(ctx, client, keys("default"), "a", stored)))

			stop := runWorker(t, w)
			defer stop()
			expectRuns(t, runs, "app.A", "app.B", "app.C", "then", "finally", "app.D")

			r := readBatch(t, db)
			assert.Equal(t, batchRow{finished: true, statuses: "succeeded,succeeded", options: r.options}, r)
			if rust {
				assert.Contains(t, r.options, `"continuation":{"chain":{"jobs":[{"id":"d"`)
			} else {
				assert.Contains(t, r.options, `"next":{"jobs":[{"job":{"id":"d"`)
			}
		})
	}
}

func TestIntegrationWorkerCancelsABatchWhenAJobFails(t *testing.T) {
	for name, rust := range map[string]bool{"go": false, "rust": true} {
		t.Run(name, func(t *testing.T) {
			client := setupRedis(t)
			db, batches := setupBatches(t)
			ctx := context.Background()
			runs := make(chan string, 16)
			w := batchWorker(t, New(client, time.Second), batches, runs)
			stored := chainWithBatch(rust, []string{"app.B", "app.Boom", "app.C"},
				`{"then":[{"job":"app.Done","data":null}],"catch":[{"job":"app.Done","data":null}],"finally":[{"job":"app.Done","data":null}]}`)
			require.NoError(t, ran(push.Run(ctx, client, keys("default"), "a", stored)))

			stop := runWorker(t, w)
			defer stop()
			expectRuns(t, runs, "app.A", "app.B", "app.Boom", "catch:"+assert.AnError.Error(), "finally")

			r := readBatch(t, db)
			assert.Equal(t, batchRow{pending: 1, failed: 1, cancelled: true, finished: true, statuses: "succeeded,failed,skipped", options: r.options}, r)
		})
	}
}

func TestIntegrationWorkerFailsABatchedJobWithoutBatches(t *testing.T) {
	client := setupRedis(t)
	ctx := context.Background()
	failed := make(chan error, 1)
	w := NewWorker(New(client, time.Second), WorkerOptions{Queues: []string{"default"}, Failed: func(_ context.Context, _ *Job, err error) { failed <- err }})
	w.Register("app.B", func(context.Context, *Job) error { t.Error("the job ran"); return nil })
	require.NoError(t, ran(push.Run(ctx, client, keys("default"), "b", `{"version":1,"id":"b","job":"app.B","data":null,"dispatched_at":1,"batch":"batch-1"}`)))

	stop := runWorker(t, w)
	defer stop()
	select {
	case err := <-failed:
		assert.ErrorIs(t, err, ErrNoBatches)
	case <-time.After(10 * time.Second):
		t.Fatal("the job wasn't failed")
	}
}
