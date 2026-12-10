//go:build integration

package nativequeue

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

func setupRedis(t *testing.T) *redis.Client {
	t.Helper()
	ctx := context.Background()
	container, err := tcredis.Run(ctx, "redis:7-alpine")
	require.NoError(t, err)
	t.Cleanup(func() { container.Terminate(ctx) })
	endpoint, err := container.Endpoint(ctx, "")
	require.NoError(t, err)
	client := redis.NewClient(&redis.Options{Addr: endpoint, ContextTimeoutEnabled: true})
	t.Cleanup(func() { client.Close() })
	return client
}

func TestIntegrationDispatchReserveDelete(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()

	id, err := q.Dispatch(ctx, "default", "app.Ping", map[string]int{"n": 1}, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 1, client.LLen(ctx, "queues:{default}:notify").Val())

	job, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, id, job.ID)
	assert.Equal(t, id, job.member)
	assert.Equal(t, "app.Ping", job.Name)
	assert.JSONEq(t, `{"n":1}`, string(job.Data))
	assert.Equal(t, 1, job.Attempts)
	assert.Equal(t, "default", job.Queue)
	assert.Zero(t, client.LLen(ctx, "queues:{default}:notify").Val(), "reserving takes the job's token")

	held, err := job.Delete(ctx)
	require.NoError(t, err)
	assert.True(t, held)
	for _, k := range keys("default") {
		assert.Zero(t, client.Exists(ctx, k).Val(), k)
	}

	job, err = q.Reserve(ctx, "default")
	require.NoError(t, err)
	assert.Nil(t, job)
}

func TestIntegrationDelayedDispatchComesDue(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()

	_, err := q.Dispatch(ctx, "default", "app.Later", nil, 300*time.Millisecond)
	require.NoError(t, err)
	score := client.ZRangeWithScores(ctx, "queues:{default}:delayed", 0, -1).Val()
	require.Len(t, score, 1)
	assert.InDelta(t, time.Now().Add(300*time.Millisecond).UnixMilli(), score[0].Score, 200, "scored in unix ms")

	job, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	assert.Nil(t, job)

	time.Sleep(350 * time.Millisecond)
	job, err = q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, "app.Later", job.Name)
}

func TestIntegrationReleaseKeepsThePayloadAndAttempts(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()

	// A payload as the frameworks write it, with fields this package doesn't read.
	stored := `{"version":1,"id":"0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e6f","job":"app.Chained","data":{"x":1},` +
		`"dispatched_at":1700000000,"context":{"user":7},"hidden_context":{"tenant":"t"},"trace":{"traceparent":"00-abc-def-01"},` +
		`"chain":{"jobs":[{"id":"0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e70","job":"app.Next","data":null}]},"batch":"0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e71"}`
	require.NoError(t, ran(push.Run(ctx, client, keys("default"), "m1", stored)))

	job, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, "0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e6f", job.ID)
	assert.Equal(t, "m1", job.member)

	held, err := job.Release(ctx, 0)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Equal(t, stored, client.HGet(ctx, "queues:{default}:payloads", "m1").Val())

	job, err = q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, 2, job.Attempts)
	assert.Equal(t, stored, string(job.Payload))

	held, err = job.Release(ctx, time.Minute)
	require.NoError(t, err)
	assert.True(t, held)
	assert.EqualValues(t, 1, client.ZCard(ctx, "queues:{default}:delayed").Val())
	assert.Zero(t, client.ZCard(ctx, "queues:{default}:reserved").Val())
}

func TestIntegrationALapsedReservationIsTakenOver(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()

	_, err := q.Dispatch(ctx, "default", "app.Slow", nil, 0)
	require.NoError(t, err)
	first, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, first)

	held, err := first.Renew(ctx)
	require.NoError(t, err)
	assert.True(t, held)

	client.ZAdd(ctx, "queues:{default}:reserved", redis.Z{Score: 0, Member: first.member})
	second, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, 2, second.Attempts)

	for name, op := range map[string]func(context.Context) (bool, error){
		"renew": first.Renew, "delete": first.Delete, "release": func(ctx context.Context) (bool, error) { return first.Release(ctx, 0) },
	} {
		held, err := op(ctx)
		require.NoError(t, err, name)
		assert.False(t, held, name)
	}
	held, err = second.Delete(ctx)
	require.NoError(t, err)
	assert.True(t, held)
}

func TestIntegrationReserveTakesQueuesInOrder(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()

	_, err := q.Dispatch(ctx, "low", "app.Low", nil, 0)
	require.NoError(t, err)
	_, err = q.Dispatch(ctx, "high", "app.High", nil, 0)
	require.NoError(t, err)

	job, err := q.Reserve(ctx, "high", "low")
	require.NoError(t, err)
	assert.Equal(t, "app.High", job.Name)
	job, err = q.Reserve(ctx, "high", "low")
	require.NoError(t, err)
	assert.Equal(t, "app.Low", job.Name)
}

func TestIntegrationBlockingReserveWakesAndHandsBackTokens(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 2*time.Second)
	ctx := context.Background()

	go func() {
		time.Sleep(200 * time.Millisecond)
		_, _ = q.Dispatch(ctx, "default", "app.Woken", nil, 0)
	}()
	start := time.Now()
	job, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Less(t, time.Since(start), time.Second)
	assert.Zero(t, client.LLen(ctx, "queues:{default}:notify").Val())

	// Woken by "low", but "high" came due first and wins: low's token goes back.
	_, err = q.Dispatch(ctx, "high", "app.High", nil, 300*time.Millisecond)
	require.NoError(t, err)
	go func() {
		time.Sleep(500 * time.Millisecond)
		_, _ = q.Dispatch(ctx, "low", "app.Low", nil, 0)
	}()
	job, err = q.Reserve(ctx, "high", "low")
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, "app.High", job.Name)
	assert.EqualValues(t, 1, client.LLen(ctx, "queues:{low}:notify").Val())
	assert.Zero(t, client.LLen(ctx, "queues:{high}:notify").Val())
}

func TestIntegrationUnreadablePayloadIsReturnedWithItsError(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()
	require.NoError(t, client.RPush(ctx, "queues:{default}", "bad", "v2").Err())
	require.NoError(t, client.HSet(ctx, "queues:{default}:payloads", "bad", "not json", "v2", `{"version":2,"job":"app.New"}`).Err())

	for range 2 {
		job, err := q.Reserve(ctx, "default")
		require.Error(t, err)
		require.NotNil(t, job)
		held, err := job.Delete(ctx)
		require.NoError(t, err)
		assert.True(t, held)
	}
}

func TestIntegrationDispatchBulk(t *testing.T) {
	client := setupRedis(t)
	q := New(client, 0)
	ctx := context.Background()

	jobs := make([]Pending, 1500)
	for i := range jobs {
		jobs[i] = Pending{Name: "app.N", Data: i}
	}
	ids, err := q.DispatchBulk(ctx, "default", jobs)
	require.NoError(t, err)
	require.Len(t, ids, 1500)
	assert.EqualValues(t, 1500, client.LLen(ctx, "queues:{default}").Val())
	assert.EqualValues(t, 1500, client.LLen(ctx, "queues:{default}:notify").Val())

	job, err := q.Reserve(ctx, "default")
	require.NoError(t, err)
	assert.Equal(t, ids[0], job.ID)
	assert.Equal(t, "0", string(job.Data))
}

func runWorker(t *testing.T, w *Worker) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	return func() {
		cancel()
		require.NoError(t, <-done)
	}
}

func TestIntegrationWorkerRetriesThenFails(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	var runs atomic.Int32
	failed := make(chan error, 1)
	w := NewWorker(q, WorkerOptions{
		Queues:  []string{"default"},
		Tries:   3,
		Backoff: []time.Duration{0, 100 * time.Millisecond},
		Failed:  func(_ context.Context, job *Job, err error) { failed <- err },
	})
	w.Register("app.Flaky", func(_ context.Context, job *Job) error {
		return errors.New("attempt " + strconv.Itoa(int(runs.Add(1))))
	})
	_, err := q.Dispatch(ctx, "default", "app.Flaky", nil, 0)
	require.NoError(t, err)

	stop := runWorker(t, w)
	defer stop()
	select {
	case err := <-failed:
		assert.EqualError(t, err, "attempt 3")
	case <-time.After(10 * time.Second):
		t.Fatal("the job wasn't failed")
	}
	assert.EqualValues(t, 3, runs.Load())
	assert.Zero(t, client.HLen(ctx, "queues:{default}:payloads").Val())
}

func TestIntegrationWorkerSucceedsAndRenewsTheLease(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	w := NewWorker(q, WorkerOptions{Queues: []string{"default"}})
	w.heartbeat = 50 * time.Millisecond
	done := make(chan struct{})
	w.Register("app.Slow", func(ctx context.Context, job *Job) error {
		before := client.ZScore(ctx, "queues:{default}:reserved", job.member).Val()
		time.Sleep(200 * time.Millisecond)
		assert.Greater(t, client.ZScore(ctx, "queues:{default}:reserved", job.member).Val(), before)
		close(done)
		return nil
	})
	_, err := q.Dispatch(ctx, "default", "app.Slow", nil, 0)
	require.NoError(t, err)

	stop := runWorker(t, w)
	<-done
	stop()
	assert.Zero(t, client.HLen(ctx, "queues:{default}:payloads").Val())
}

func TestIntegrationWorkerFailsPanicsUnknownAndExhaustedJobs(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	failed := make(chan error, 3)
	w := NewWorker(q, WorkerOptions{
		Queues: []string{"default"},
		Failed: func(_ context.Context, _ *Job, err error) { failed <- err },
	})
	w.Register("app.Panics", func(context.Context, *Job) error { panic("boom") })
	w.Register("app.Exhausted", func(context.Context, *Job) error { t.Error("an exhausted job ran"); return nil })
	_, err := q.Dispatch(ctx, "default", "app.Panics", nil, 0)
	require.NoError(t, err)
	_, err = q.Dispatch(ctx, "default", "app.Missing", nil, 0)
	require.NoError(t, err)
	id, err := q.Dispatch(ctx, "default", "app.Exhausted", nil, 0)
	require.NoError(t, err)
	require.NoError(t, client.HSet(ctx, "queues:{default}:attempts", id, 1).Err())

	stop := runWorker(t, w)
	defer stop()
	var errs []error
	for range 3 {
		select {
		case err := <-failed:
			errs = append(errs, err)
		case <-time.After(10 * time.Second):
			t.Fatal("not every job failed")
		}
	}
	var panicked *queue.PanicError
	assert.ErrorAs(t, errs[0], &panicked)
	assert.ErrorIs(t, errs[1], ErrUnknownJob)
	assert.ErrorIs(t, errs[2], ErrMaxAttemptsExceeded)
}
