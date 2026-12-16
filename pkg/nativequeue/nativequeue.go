// Package nativequeue dispatches jobs to Laravel Go
// (go.laravel.com) and Laravel Rust (laravel-rust) apps on Redis and runs
// jobs they dispatch.
//
// Those frameworks don't use the PHP payload format. A job is JSON:
//
//	{"version":1,"id":"<uuidv7>","job":"<name>","data":{...},"dispatched_at":<unix seconds>}
//
// and each queue keeps its jobs under unprefixed keys that share the queue
// name as a hash tag:
//
//	queues:{name}           list of available job IDs
//	queues:{name}:delayed   sorted set of delayed job IDs, scored by due time in unix ms
//	queues:{name}:reserved  sorted set of reserved job IDs, scored by lease expiry in unix ms
//	queues:{name}:payloads  hash of job ID to payload
//	queues:{name}:attempts  hash of job ID to reservation count
//	queues:{name}:notify    list of tokens that blocking workers wait on
//
// Laravel 13's PHP queue uses the same key shape, so don't give a PHP queue
// and a native queue the same name on the same Redis database.
package nativequeue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Lease is how long a reservation lasts without renewal. Heartbeat is
// how often the worker renews it. Both match the frameworks.
const (
	Lease     = 60 * time.Second
	Heartbeat = 15 * time.Second
)

const payloadVersion = 1

// Queue reads and writes the frameworks' Redis queues.
type Queue struct {
	client   redis.Cmdable
	blockFor time.Duration
}

// New returns a Queue on client. When blockFor is positive, Reserve waits
// up to blockFor (in whole seconds, like BLPOP) for a job to arrive. Enable
// ContextTimeoutEnabled on the client so canceling ctx ends that wait.
func New(client redis.Cmdable, blockFor time.Duration) *Queue {
	return &Queue{client: client, blockFor: blockFor}
}

type payload struct {
	Version      int             `json:"version"`
	ID           string          `json:"id"`
	Job          string          `json:"job"`
	Data         json.RawMessage `json:"data"`
	DispatchedAt int64           `json:"dispatched_at"`
}

func newPayload(name string, data any) (id string, encoded []byte, err error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", nil, fmt.Errorf("nativequeue: the data of %s can't be encoded: %w", name, err)
	}
	u, err := uuid.NewV7()
	if err != nil {
		return "", nil, err
	}
	encoded, err = json.Marshal(payload{Version: payloadVersion, ID: u.String(), Job: name, Data: raw, DispatchedAt: time.Now().Unix()})

	return u.String(), encoded, err
}

// Dispatch queues the job named name with data encoded as JSON, available
// after delay. It returns the job ID. The name is the job's JobName in Laravel
// Go or its name in Laravel Rust.
func (q *Queue) Dispatch(ctx context.Context, queue, name string, data any, delay time.Duration) (string, error) {
	id, p, err := newPayload(name, data)
	if err != nil {
		return "", err
	}
	args := []any{id, p}
	if delay > 0 {
		args = append(args, unixMilli(delay))
	}

	return id, ran(push.Run(ctx, q.client, keys(queue), args...))
}

// Pending is a job for DispatchBulk.
type Pending struct {
	Name string
	Data any
}

// DispatchBulk queues jobs to run now, a thousand per round trip, and
// returns their IDs in order. If it fails partway, earlier jobs may be
// queued.
func (q *Queue) DispatchBulk(ctx context.Context, queue string, jobs []Pending) ([]string, error) {
	ids := make([]string, 0, len(jobs))
	for chunk := range slices.Chunk(jobs, 1000) {
		args := make([]any, 0, 2*len(chunk))
		chunkIDs := make([]string, 0, len(chunk))
		for _, j := range chunk {
			id, p, err := newPayload(j.Name, j.Data)
			if err != nil {
				return ids, err
			}
			args = append(args, id, p)
			chunkIDs = append(chunkIDs, id)
		}
		if err := ran(bulk.Run(ctx, q.client, keys(queue), args...)); err != nil {
			return ids, err
		}
		ids = append(ids, chunkIDs...)
	}

	return ids, nil
}

// Job is a reserved job. Settle it with Delete or Release. Call Renew
// at least once per Lease while it runs.
type Job struct {
	ID       string
	Name     string
	Data     json.RawMessage
	Queue    string
	Attempts int
	// Payload is the job as stored, with the fields this package doesn't
	// read, such as context, trace, chain and batch.
	Payload []byte

	q            *Queue
	member       string
	dispatchedAt int64
}

// Reserve takes the next job from the first of queues that has one, or
// returns nil when none does within the Queue's blockFor. When the payload
// can't be read, it returns the job with the error so the caller can
// Delete it.
func (q *Queue) Reserve(ctx context.Context, queues ...string) (*Job, error) {
	job, err := q.take(ctx, queues, "")
	if job != nil || err != nil || q.blockFor <= 0 || len(queues) == 0 {
		return job, err
	}

	notify := make([]string, len(queues))
	for i, name := range queues {
		notify[i] = key(name, ":notify")
	}
	popped, err := q.client.BLPop(ctx, q.blockFor, notify...).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	job, err = q.take(ctx, queues, popped[0])
	// Hand the token back when another queue's job won, so a blocked worker
	// still wakes for the job it announced. Losing it only delays that
	// worker until its BLPOP times out, so the error isn't the job's.
	if job != nil && key(job.Queue, ":notify") != popped[0] {
		_ = q.client.RPush(ctx, popped[0], 1).Err()
	}

	return job, err
}

func (q *Queue) take(ctx context.Context, queues []string, woken string) (*Job, error) {
	for _, name := range queues {
		popped := "0"
		if key(name, ":notify") == woken {
			popped = "1"
		}
		res, err := reserve.Run(ctx, q.client, keys(name), unixMilli(0), unixMilli(Lease), popped).Slice()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, err
		}
		member, _ := res[0].(string)
		attempts, _ := res[1].(int64)
		stored, _ := res[2].(string)
		job := &Job{Queue: name, Attempts: int(attempts), Payload: []byte(stored), q: q, member: member}

		var p payload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return job, fmt.Errorf("nativequeue: job %s on %s can't be read: %w", member, name, err)
		}
		job.ID, job.Name, job.Data, job.dispatchedAt = p.ID, p.Job, p.Data, p.DispatchedAt
		if p.Version != payloadVersion {
			return job, fmt.Errorf("nativequeue: job %s is in payload format %d, which this package can't read", p.Job, p.Version)
		}

		return job, nil
	}

	return nil, nil
}

// Renew extends the reservation to Lease from now. It reports false when
// the reservation lapsed and another worker took the job.
func (j *Job) Renew(ctx context.Context) (bool, error) {
	return j.owned(ctx, renew, unixMilli(Lease))
}

// Delete removes the job. It reports false when the job was no longer
// this worker's.
func (j *Job) Delete(ctx context.Context) (bool, error) {
	return j.owned(ctx, remove)
}

// Release puts the job back, available after delay, keeping its attempts
// and its payload as stored. It reports false when the job was no longer
// this worker's.
func (j *Job) Release(ctx context.Context, delay time.Duration) (bool, error) {
	if delay > 0 {
		return j.owned(ctx, release, unixMilli(delay))
	}

	return j.owned(ctx, release)
}

func (j *Job) owned(ctx context.Context, s *redis.Script, extra ...any) (bool, error) {
	n, err := s.Run(ctx, j.q.client, keys(j.Queue), append([]any{j.member, j.Attempts}, extra...)...).Int()

	return n == 1, err
}

// ran is the error of a script that returns nothing, which Redis answers
// with nil.
func ran(cmd *redis.Cmd) error {
	if err := cmd.Err(); !errors.Is(err, redis.Nil) {
		return err
	}

	return nil
}

func keys(queue string) []string {
	return []string{key(queue, ""), key(queue, ":delayed"), key(queue, ":reserved"), key(queue, ":payloads"), key(queue, ":attempts"), key(queue, ":notify")}
}

func key(queue, suffix string) string {
	return "queues:{" + queue + "}" + suffix
}

// unixMilli is d from now in unix milliseconds, rounded up so a job never
// runs early.
func unixMilli(d time.Duration) string {
	return strconv.FormatInt(time.Now().UnixMilli()+int64((d+time.Millisecond-1)/time.Millisecond), 10)
}
