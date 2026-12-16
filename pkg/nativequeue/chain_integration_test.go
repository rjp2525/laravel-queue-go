//go:build integration

package nativequeue

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationWorkerContinuesChainsInBothShapes(t *testing.T) {
	for name, stored := range map[string]string{"go": strings.Replace(goChain, `"batch":"b",`, "", 1), "rust": rustChain} {
		t.Run(name, func(t *testing.T) {
			client := setupRedis(t)
			q := New(client, time.Second)
			ctx := context.Background()

			done := make(chan string, 3)
			w := NewWorker(q, WorkerOptions{Queues: []string{"default", "chains"}})
			for _, job := range []string{"app.First", "app.Second", "app.Third"} {
				w.Register(job, func(_ context.Context, j *Job) error { done <- j.Name; return nil })
			}
			require.NoError(t, ran(push.Run(ctx, client, keys("default"), "a", stored)))

			stop := runWorker(t, w)
			defer stop()
			for _, want := range []string{"app.First", "app.Second", "app.Third"} {
				select {
				case got := <-done:
					assert.Equal(t, want, got)
				case <-time.After(10 * time.Second):
					t.Fatalf("%s didn't run", want)
				}
			}
		})
	}
}

func TestIntegrationWorkerFailsAChainThatContinuesWithABatch(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()

	failed := make(chan error, 1)
	w := NewWorker(q, WorkerOptions{Queues: []string{"default"}, Failed: func(_ context.Context, _ *Job, err error) { failed <- err }})
	w.Register("app.First", func(context.Context, *Job) error { return nil })
	stored := `{"version":1,"id":"a","job":"app.First","data":{},"dispatched_at":1,"chain":{"jobs":[{"batch":{"id":"b"}}]}}`
	require.NoError(t, ran(push.Run(ctx, client, keys("default"), "a", stored)))

	stop := runWorker(t, w)
	defer stop()
	select {
	case err := <-failed:
		assert.ErrorIs(t, err, ErrChain)
		assert.ErrorIs(t, err, ErrNoBatches)
	case <-time.After(10 * time.Second):
		t.Fatal("the job wasn't failed")
	}
	assert.Zero(t, client.HLen(ctx, "queues:{default}:payloads").Val())
}
