package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

// ErrChain is the failure of a job that ran but whose chain can't continue.
var ErrChain = errors.New("queue: the job's chain can't continue")

// dispatchNextInChain is Laravel's Queueable::dispatchNextJobInChain. It
// returns an error wrapping ErrChain when the next job can't be built, and
// the driver's error when it can't be pushed.
func (w *Worker) dispatchNextInChain(ctx context.Context, job *Job) error {
	chained := job.ChainedJobs()
	if len(chained) == 0 {
		return nil
	}
	next, format := decodeCommand(chained[0])
	if next == nil {
		return fmt.Errorf("%w: %s: the next job is not a serialized command", ErrChain, job.DisplayName())
	}

	cur, props := job.data.Properties, next.Properties
	rest := make([]any, len(chained)-1)
	for i, c := range chained[1:] {
		rest[i] = c
	}
	props["chained"] = rest
	if s, _ := props["connection"].(string); s == "" {
		props["connection"] = cur["chainConnection"]
	}
	if s, _ := props["queue"].(string); s == "" {
		props["queue"] = cur["chainQueue"]
	}
	props["chainConnection"] = cur["chainConnection"]
	props["chainQueue"] = cur["chainQueue"]
	props["chainCatchCallbacks"] = cur["chainCatchCallbacks"]
	// Laravel's SerializesModels leaves out properties still at their default.
	for _, k := range []string{"chained", "connection", "queue", "chainConnection", "chainQueue", "chainCatchCallbacks"} {
		if v := props[k]; v == nil || (k == "chained" && len(rest) == 0) {
			delete(props, k)
		}
	}

	if conn, _ := props["connection"].(string); conn != "" && conn != w.connection {
		return fmt.Errorf("%w: %s: it continues on connection %q and this worker pushes to %q", ErrChain, job.DisplayName(), conn, w.connection)
	}

	var command string
	var err error
	if format == FormatJSON {
		var b []byte
		b, err = json.Marshal(props)
		command = string(b)
	} else {
		command, err = phpserialize.Encode(next)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrChain, job.DisplayName(), err)
	}

	// Go can't see whether the class implements ShouldBeEncrypted, so an
	// encrypted job keeps its chain encrypted.
	if enc := w.options.Encrypter; enc != nil && (isEncrypted(job.payload.Data.Command) || props["shouldBeEncrypted"] == true) {
		if command, err = enc.encryptCommand(command); err != nil {
			return fmt.Errorf("%w: %s: encrypt: %w", ErrChain, job.DisplayName(), err)
		}
	}

	payload := NewPayload(next.ClassName, command, nextPayloadOptions(job, props)...)
	payload.LogContext = job.payload.LogContext
	payload.CountCrashesAsExceptions = props["countCrashesAsExceptions"] == true
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrChain, job.DisplayName(), err)
	}

	queue, _ := props["queue"].(string)
	if queue == "" {
		queue = DefaultQueueName
	}
	if delay, ok := intProp(props["delay"]); ok && delay > 0 {
		_, err = w.driver.Later(ctx, queue, time.Duration(delay)*time.Second, data)
	} else {
		_, err = w.driver.Push(ctx, queue, data)
	}
	return err
}

// nextPayloadOptions reads the job properties Laravel's createObjectPayload
// reads. Values from methods and attributes are not in the serialized job.
func nextPayloadOptions(job *Job, props map[string]any) []PayloadOption {
	opts := []PayloadOption{WithLaravelVersion(job.LaravelVersion())}
	if n, ok := intProp(props["tries"]); ok {
		opts = append(opts, WithMaxTries(n))
	}
	if n, ok := intProp(props["maxExceptions"]); ok {
		opts = append(opts, WithMaxExceptions(n))
	}
	if n, ok := intProp(props["timeout"]); ok {
		opts = append(opts, WithTimeout(n))
	}
	if n, ok := intProp(props["retryUntil"]); ok {
		opts = append(opts, WithRetryUntil(int64(n)))
	}
	if n, ok := intProp(props["delay"]); ok {
		opts = append(opts, WithDelay(time.Duration(n)*time.Second))
	}
	if b := props["backoff"]; b != nil {
		if arr, ok := b.(*phpserialize.Array); ok {
			b = arr.Values
		}
		opts = append(opts, WithBackoff(b))
	}
	if props["failOnTimeout"] == true {
		opts = append(opts, WithFailOnTimeout(true))
	}
	if props["deleteWhenMissingModels"] == true {
		opts = append(opts, WithDeleteWhenMissingModels(true))
	}
	if id, _ := props["batchId"].(string); id != "" {
		opts = append(opts, WithBatchID(id))
	}
	return opts
}

// intProp reads an integer property decoded from PHP (int64) or JSON (float64).
func intProp(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}
