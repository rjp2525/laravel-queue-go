//go:build integration

package queue

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runChainWorker(t *testing.T, driver *RedisDriver, queue string, ran *[]string) {
	t.Helper()
	w := NewWorker(driver, WorkerOptions{Queue: queue, StopOnEmpty: true, Sleep: 10 * time.Millisecond})
	w.RegisterDefault(func(_ context.Context, j *Job) error {
		*ran = append(*ran, fmt.Sprintf("%s %s%d", j.CommandName(), j.GetString("label"), j.GetInt("n")))
		return nil
	})
	require.NoError(t, w.Run(context.Background()))
}

func TestIntegrationWorkerRunsGoChain(t *testing.T) {
	driver := newTestDriver(setupRedis(t))
	require.NoError(t, NewDispatcher(driver).DispatchWithOptions(context.Background(), DispatchOptions{
		Job: `App\Jobs\A`, Queue: "podcasts", Args: map[string]any{"n": 1},
		Chain: []ChainedJob{{Job: `App\Jobs\B`, Args: map[string]any{"n": 2}}, {Job: `App\Jobs\C`, Args: map[string]any{"n": 3}}},
	}))

	var ran []string
	runChainWorker(t, driver, "podcasts", &ran)

	assert.Equal(t, []string{`App\Jobs\A 1`, `App\Jobs\B 2`, `App\Jobs\C 3`}, ran)
}

func TestIntegrationWorkerRunsLaravelChain(t *testing.T) {
	driver := newTestDriver(setupRedis(t))
	_, err := driver.Push(context.Background(), "x", []byte(laravelChain(t)["first"]))
	require.NoError(t, err)

	var ran []string
	runChainWorker(t, driver, "x", &ran)
	// The last job was chained with ->delay(1).
	time.Sleep(1100 * time.Millisecond)
	runChainWorker(t, driver, "x", &ran)

	assert.Equal(t, []string{`App\Jobs\ChainA one0`, `App\Jobs\ChainB two0`, `App\Jobs\ChainC three0`}, ran)
}
