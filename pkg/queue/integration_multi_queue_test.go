//go:build integration

package queue

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationWorkerRunsQueuesInPriorityOrder(t *testing.T) {
	client := setupRedis(t)
	driver := newTestDriver(client)
	ctx := context.Background()

	for _, q := range []string{"low", "low", "high", "high"} {
		_, err := driver.Push(ctx, q, testPayload(t, `App\Jobs\`+q))
		require.NoError(t, err)
	}

	var order []string
	worker := NewWorker(driver, WorkerOptions{Queue: "high,low", StopOnEmpty: true})
	worker.RegisterDefault(func(_ context.Context, job *Job) error {
		order = append(order, job.Queue())
		return nil
	})
	require.NoError(t, worker.Run(ctx))

	assert.Equal(t, []string{"high", "high", "low", "low"}, order)
	for _, q := range []string{"high", "low"} {
		n, err := driver.Size(ctx, q)
		require.NoError(t, err)
		assert.Zero(t, n, "%s is acked", q)
	}
}
