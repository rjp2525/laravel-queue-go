//go:build integration

package nativequeue

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func waitFailed(t *testing.T, failed <-chan error) error {
	t.Helper()
	select {
	case err := <-failed:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the job wasn't failed")
		return nil
	}
}

func TestIntegrationJobOptionsReplaceTheWorkersTriesAndBackoff(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	var runs atomic.Int32
	var times []time.Time
	failed := make(chan error, 1)
	w := NewWorker(q, WorkerOptions{Queues: []string{"default"}, Tries: 1, Failed: func(_ context.Context, _ *Job, err error) { failed <- err }})
	w.RegisterWith("app.Flaky", JobOptions{Tries: 3, Backoff: []time.Duration{time.Second}}, func(context.Context, *Job) error {
		runs.Add(1)
		times = append(times, time.Now())
		return errors.New("flaky")
	})
	_, err := q.Dispatch(ctx, "default", "app.Flaky", nil, 0)
	require.NoError(t, err)

	stop := runWorker(t, w)
	defer stop()
	assert.EqualError(t, waitFailed(t, failed), "flaky")
	assert.EqualValues(t, 3, runs.Load())
	assert.GreaterOrEqual(t, times[2].Sub(times[1]), time.Second)
}

func TestIntegrationTimeoutCancelsTheAttemptAndRetries(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	var runs atomic.Int32
	failed := make(chan error, 1)
	w := NewWorker(q, WorkerOptions{Queues: []string{"default"}, Failed: func(_ context.Context, _ *Job, err error) { failed <- err }})
	w.RegisterWith("app.Slow", JobOptions{Tries: 2, Timeout: 100 * time.Millisecond}, func(ctx context.Context, _ *Job) error {
		runs.Add(1)
		<-ctx.Done()
		return ctx.Err()
	})
	_, err := q.Dispatch(ctx, "default", "app.Slow", nil, 0)
	require.NoError(t, err)

	stop := runWorker(t, w)
	defer stop()
	assert.ErrorIs(t, waitFailed(t, failed), ErrTimeout)
	assert.EqualValues(t, 2, runs.Load())
}

func TestIntegrationRetryForReplacesTries(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	var runs, lateRuns atomic.Int32
	done := make(chan struct{})
	failed := make(chan error, 2)
	w := NewWorker(q, WorkerOptions{Queues: []string{"default"}, Failed: func(_ context.Context, _ *Job, err error) { failed <- err }})
	w.RegisterWith("app.Window", JobOptions{RetryFor: time.Minute}, func(context.Context, *Job) error {
		if runs.Add(1) < 3 {
			return errors.New("not yet")
		}
		close(done)
		return nil
	})
	w.RegisterWith("app.Late", JobOptions{RetryFor: 3 * time.Second, Backoff: []time.Duration{5 * time.Second}}, func(context.Context, *Job) error {
		lateRuns.Add(1)
		return errors.New("too late")
	})
	w.RegisterWith("app.Expired", JobOptions{RetryFor: time.Second}, func(context.Context, *Job) error {
		t.Error("an expired job ran")
		return nil
	})
	_, err := q.Dispatch(ctx, "default", "app.Window", nil, 0)
	require.NoError(t, err)

	stop := runWorker(t, w)
	defer stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the job wasn't retried past the default single try")
	}

	late := `{"version":1,"id":"0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e6e","job":"app.Late","data":null,"dispatched_at":` + strconv.FormatInt(time.Now().Unix()-1, 10) + `}`
	require.NoError(t, ran(push.Run(ctx, client, keys("default"), "late", late)))
	err = waitFailed(t, failed)
	assert.ErrorIs(t, err, ErrRetryFor)
	assert.ErrorContains(t, err, "too late", "the attempt's error is kept")
	assert.EqualValues(t, 1, lateRuns.Load())

	expired := `{"version":1,"id":"0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e6f","job":"app.Expired","data":null,"dispatched_at":1700000000}`
	require.NoError(t, ran(push.Run(ctx, client, keys("default"), "expired", expired)))
	assert.ErrorIs(t, waitFailed(t, failed), ErrRetryFor)
}
