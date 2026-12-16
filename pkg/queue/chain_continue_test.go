package queue

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type chainPush struct {
	queue   string
	delay   time.Duration
	payload []byte
}

type chainContinueDriver struct {
	mockDriver
	pushes  []chainPush
	deleted int
	pushErr error
}

func (d *chainContinueDriver) Push(_ context.Context, queue string, payload []byte) (string, error) {
	d.pushes = append(d.pushes, chainPush{queue, 0, payload})
	return "", d.pushErr
}

func (d *chainContinueDriver) Later(_ context.Context, queue string, delay time.Duration, payload []byte) (string, error) {
	d.pushes = append(d.pushes, chainPush{queue, delay, payload})
	return "", d.pushErr
}

func (d *chainContinueDriver) Delete(context.Context, *RawJob) error {
	d.deleted++
	return nil
}

func runChainJob(t *testing.T, driver *chainContinueDriver, body string, opts WorkerOptions, handlerErr error) {
	t.Helper()
	w := NewWorker(driver, opts)
	w.RegisterDefault(func(context.Context, *Job) error { return handlerErr })
	w.process(context.Background(), &RawJob{Body: body, Queue: "x"})
}

// laravelChain holds the payloads of Bus::chain([A, B, C->delay(1)])
// ->onQueue('x')->catch(...) from Laravel 13: the first as dispatched and
// each later one as Laravel's worker pushed it after the job before it ran.
func laravelChain(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../../testdata/fixtures/laravel13_chain.json")
	require.NoError(t, err)
	var chain map[string]string
	require.NoError(t, json.Unmarshal(data, &chain))
	return chain
}

// comparablePayload drops what differs on every dispatch, and the keys this
// package adds that Laravel doesn't write, and decodes the command.
func comparablePayload(t *testing.T, payload []byte) (map[string]any, any) {
	t.Helper()
	var p map[string]any
	require.NoError(t, json.Unmarshal(payload, &p))
	for _, k := range []string{"uuid", "id", "createdAt", "pushedAt", "tags"} {
		delete(p, k)
	}
	data := p["data"].(map[string]any)
	command, err := phpserialize.Decode(data["command"].(string))
	require.NoError(t, err)
	delete(data, "command")
	return p, command
}

func TestWorkerContinuesLaravelChainLikeLaravel(t *testing.T) {
	chain := laravelChain(t)
	for _, step := range []struct {
		ran, next string
		delay     time.Duration
	}{
		{"first", "second", 0},
		{"second", "third", time.Second},
	} {
		t.Run(step.ran, func(t *testing.T) {
			driver := &chainContinueDriver{}
			runChainJob(t, driver, chain[step.ran], WorkerOptions{Queue: "x"}, nil)

			require.Len(t, driver.pushes, 1)
			assert.Equal(t, 1, driver.deleted)
			got := driver.pushes[0]
			assert.Equal(t, "x", got.queue)
			assert.Equal(t, step.delay, got.delay)

			gotPayload, gotCommand := comparablePayload(t, got.payload)
			wantPayload, wantCommand := comparablePayload(t, []byte(chain[step.next]))
			assert.Equal(t, wantPayload, gotPayload)

			// PHP serializes the catch closure again, which changes its hash.
			// Go carries it forward as it was.
			_, ranCommand := comparablePayload(t, []byte(chain[step.ran]))
			callbacks := ranCommand.(*phpserialize.Object).Properties["chainCatchCallbacks"]
			require.NotNil(t, callbacks)
			assert.Equal(t, callbacks, gotCommand.(*phpserialize.Object).Properties["chainCatchCallbacks"])
			delete(gotCommand.(*phpserialize.Object).Properties, "chainCatchCallbacks")
			delete(wantCommand.(*phpserialize.Object).Properties, "chainCatchCallbacks")
			assert.Equal(t, wantCommand, gotCommand)
		})
	}
}

func TestWorkerEndsLaravelChainAfterLastJob(t *testing.T) {
	driver := &chainContinueDriver{}
	runChainJob(t, driver, laravelChain(t)["third"], WorkerOptions{Queue: "x"}, nil)

	assert.Empty(t, driver.pushes)
	assert.Equal(t, 1, driver.deleted)
}

func TestWorkerDoesNotContinueChainOfFailedJob(t *testing.T) {
	driver := &chainContinueDriver{}
	runChainJob(t, driver, laravelChain(t)["first"], WorkerOptions{Queue: "x", MaxTries: 1}, errors.New("boom"))

	assert.Empty(t, driver.pushes)
}

func TestWorkerRetriesJobWhenNextCannotBePushed(t *testing.T) {
	driver := &chainContinueDriver{pushErr: errors.New("redis down")}
	runChainJob(t, driver, laravelChain(t)["first"], WorkerOptions{Queue: "x", MaxTries: 3}, nil)

	assert.Len(t, driver.pushes, 1)
	assert.Zero(t, driver.deleted, "released for a retry, not deleted")
}

func TestWorkerFailsChainOnAnotherConnection(t *testing.T) {
	next, err := phpserialize.MarshalObject(`App\Jobs\B`, map[string]any{})
	require.NoError(t, err)
	command, err := phpserialize.MarshalObject(`App\Jobs\A`, map[string]any{
		"chained": []any{next}, "chainConnection": "sqs",
	})
	require.NoError(t, err)
	body, err := json.Marshal(NewPayload(`App\Jobs\A`, command))
	require.NoError(t, err)

	driver := &chainContinueDriver{}
	failedLog := &failedRecords{}
	w := NewWorker(driver, WorkerOptions{Queue: "x"})
	w.RegisterDefault(func(context.Context, *Job) error { return nil })
	w.SetFailedProvider(failedLog)
	w.process(context.Background(), &RawJob{Body: string(body), Queue: "x"})

	assert.Empty(t, driver.pushes)
	assert.Equal(t, 1, driver.deleted)
	require.Len(t, failedLog.records, 1)
	assert.Contains(t, failedLog.records[0].Exception, `"sqs"`)
}

func TestWorkerContinuesGoChain(t *testing.T) {
	for _, format := range []CommandFormat{FormatPHP, FormatJSON} {
		driver := &chainContinueDriver{}
		require.NoError(t, NewDispatcher(driver, WithCommandFormat(format)).DispatchWithOptions(context.Background(), DispatchOptions{
			Job: `App\Jobs\A`, Queue: "podcasts", Args: map[string]any{"n": 1},
			Chain: []ChainedJob{{Job: `App\Jobs\B`, Args: map[string]any{"n": 2}}, {Job: `App\Jobs\C`, Args: map[string]any{"n": 3}}},
		}))

		for _, want := range []struct {
			job   string
			n     int64
			chain int
		}{{`App\Jobs\B`, 2, 1}, {`App\Jobs\C`, 3, 0}} {
			last := driver.pushes[len(driver.pushes)-1]
			require.Equal(t, "podcasts", last.queue)
			runChainJob(t, driver, string(last.payload), WorkerOptions{Queue: "podcasts"}, nil)

			next := driver.pushes[len(driver.pushes)-1]
			job, err := ParseJob(context.Background(), &RawJob{Body: string(next.payload), Queue: next.queue}, driver)
			require.NoError(t, err)
			assert.Equal(t, want.job, job.CommandName())
			assert.Equal(t, want.n, job.GetInt("n"))
			assert.Len(t, job.ChainedJobs(), want.chain)
			assert.Equal(t, "podcasts", job.GetString("chainQueue"))
		}
	}
}

func TestWorkerEncryptsNextJobOfEncryptedJob(t *testing.T) {
	enc, err := NewEncrypter("base64:"+"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "aes-256-cbc")
	require.NoError(t, err)
	driver := &chainContinueDriver{}
	require.NoError(t, NewDispatcher(driver, WithEncrypter(enc)).DispatchWithOptions(context.Background(), DispatchOptions{
		Job: `App\Jobs\A`, Queue: "x", Chain: []ChainedJob{{Job: `App\Jobs\B`, Args: map[string]any{"secret": "s"}}},
	}))

	runChainJob(t, driver, string(driver.pushes[0].payload), WorkerOptions{Queue: "x", Encrypter: enc}, nil)

	require.Len(t, driver.pushes, 2)
	var next LaravelPayload
	require.NoError(t, json.Unmarshal(driver.pushes[1].payload, &next))
	assert.True(t, isEncrypted(next.Data.Command))
	job, err := parseJob(context.Background(), &RawJob{Body: string(driver.pushes[1].payload)}, driver, enc)
	require.NoError(t, err)
	assert.Equal(t, "s", job.GetString("secret"))
}
