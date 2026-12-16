//go:build integration

package nativequeue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbtest"
)

func TestIntegrationWorkerKeepsJobsThatFailForGood(t *testing.T) {
	client := setupRedis(t)
	q := New(client, time.Second)
	ctx := context.Background()
	db, rec := dbtest.Open()

	failed := make(chan error, 2)
	w := NewWorker(q, WorkerOptions{
		Queues:     []string{"default"},
		Failed:     func(_ context.Context, _ *Job, err error) { failed <- err },
		FailedJobs: &FailedJobs{DB: db, Dialect: dialect.MySQL},
	})
	w.Register("app.Broken", func(context.Context, *Job) error { return errors.New("boom") })
	id, err := q.Dispatch(ctx, "default", "app.Broken", nil, 0)
	require.NoError(t, err)
	stored := client.HGet(ctx, "queues:{default}:payloads", id).Val()
	require.NoError(t, client.RPush(ctx, "queues:{default}", "bad").Err())
	require.NoError(t, client.HSet(ctx, "queues:{default}:payloads", "bad", "not json").Err())

	stop := runWorker(t, w)
	defer stop()
	for range 2 {
		select {
		case <-failed:
		case <-time.After(10 * time.Second):
			t.Fatal("not every job failed")
		}
	}

	var inserts []dbtest.Call
	for _, c := range rec.Calls() {
		if c.Query[:6] == "INSERT" {
			inserts = append(inserts, c)
		}
	}
	require.Len(t, inserts, 2)
	assert.Equal(t, []any{id, "redis", "default", stored, "boom"}, inserts[0].Args[:5])
	assert.Equal(t, "not json", inserts[1].Args[3])
	assert.NotEmpty(t, inserts[1].Args[0])
}
