// Package horizon records jobs that Go workers push and run in Laravel
// Horizon's Redis keys, so they show up on the Horizon dashboard (recent,
// pending, completed, failed, metrics and monitored tags) like jobs run by
// PHP. It mirrors Horizon's RedisQueue, its job listeners and its job, tag and
// metrics repositories. It does not run supervisors or trim Horizon's lists:
// "php artisan horizon" does that.
package horizon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/events"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

// DefaultPrefix is config('horizon.prefix') for an app named "Laravel".
const DefaultPrefix = "laravel_horizon:"

type Config struct {
	// Prefix is config('horizon.prefix'). It replaces the Redis connection's
	// own prefix, as it does in Horizon.
	Prefix string
	// Connection is the queue connection name Horizon records ("redis").
	Connection string
	// Trim is config('horizon.trim'), in minutes. Zero keeps Horizon's default.
	Trim Trim
	// Logger receives errors writing Horizon records. They never fail the
	// queue operation the record is about.
	Logger *slog.Logger
}

type Trim struct {
	Pending   int // default 60
	Completed int // default 60
	Failed    int // default 10080
	Monitored int // default 10080
}

// Driver is a queue.RedisDriver that keeps Horizon's records, like Horizon's
// RedisQueue. Call Listen with the worker's events for completion metrics and
// failures.
type Driver struct {
	*queue.RedisDriver
	client redis.Cmdable
	cfg    Config
}

// NewDriver wraps inner. client is the Redis connection Horizon uses
// (config('horizon.use')), without a key prefix.
func NewDriver(inner *queue.RedisDriver, client redis.Cmdable, cfg Config) *Driver {
	if cfg.Prefix == "" {
		cfg.Prefix = DefaultPrefix
	}
	if cfg.Connection == "" {
		cfg.Connection = queue.DefaultConnection
	}
	cfg.Trim.Pending = cmp.Or(cfg.Trim.Pending, 60)
	cfg.Trim.Completed = cmp.Or(cfg.Trim.Completed, 60)
	cfg.Trim.Failed = cmp.Or(cfg.Trim.Failed, 10080)
	cfg.Trim.Monitored = cmp.Or(cfg.Trim.Monitored, 10080)
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	d := &Driver{RedisDriver: inner, client: client, cfg: cfg}
	inner.OnMigrated(d.migrated)
	return d
}

// migrated is JobsMigrated: MarkJobsAsMigrated, which puts due delayed and
// released jobs back to pending with no delay.
func (d *Driver) migrated(ctx context.Context, payloads []string) {
	now := microtime()
	ctx = context.WithoutCancel(ctx)
	_, err := d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, p := range payloads {
			if j, ok := parse(p); ok {
				pipe.HSet(ctx, d.key(j.id()), "status", "pending", "payload", p, "updated_at", now, "delay", 0)
			}
		}
		return nil
	})
	d.check(err)
}

// Listen records completed and failed jobs from the worker's events, like
// Horizon's MarkJobAsComplete, UpdateJobMetrics, MarkJobAsFailed and
// StoreTagsForFailedJob listeners. *queue.Worker, *queue.Manager and
// *events.Bus satisfy the argument.
func (d *Driver) Listen(bus interface {
	On(events.EventType, events.Listener)
}) {
	bus.On(events.JobProcessed, d.processed)
	bus.On(events.JobFailed, d.failed)
}

// Push is RedisQueue::pushRaw: JobPayload::prepare, then StoreJob before the
// push and StoreMonitoredTags after it.
func (d *Driver) Push(ctx context.Context, queueName string, payload []byte) (string, error) {
	return d.push(ctx, queueName, payload, func(p []byte) (string, error) {
		return d.RedisDriver.Push(ctx, queueName, p)
	})
}

// Later is RedisQueue::later.
func (d *Driver) Later(ctx context.Context, queueName string, delay time.Duration, payload []byte) (string, error) {
	return d.push(ctx, queueName, payload, func(p []byte) (string, error) {
		return d.RedisDriver.Later(ctx, queueName, delay, p)
	})
}

func (d *Driver) push(ctx context.Context, queueName string, payload []byte, push func([]byte) (string, error)) (string, error) {
	p, j, err := prepare(payload)
	if err != nil {
		return "", err
	}
	d.pushed(ctx, queueName, j, p)
	if id, err := push(p); err != nil {
		return id, err
	}
	d.storeMonitoredTags(ctx, j)
	return j.id(), nil
}

// Pop is RedisQueue::pop firing JobReserved: MarkJobAsReserved.
func (d *Driver) Pop(ctx context.Context, queueName string) (*queue.RawJob, error) {
	raw, err := d.RedisDriver.Pop(ctx, queueName)
	if err != nil || raw == nil {
		return raw, err
	}
	if j, ok := parse(raw.Reserved); ok {
		now := microtime()
		// The worker cancels ctx on Stop, after the job is already reserved.
		d.check(d.client.HSet(context.WithoutCancel(ctx), d.key(j.id()),
			"status", "reserved",
			"payload", raw.Reserved,
			"updated_at", now,
			"reserved_at", now,
		).Err())
	}
	return raw, nil
}

// Release is RedisQueue::deleteAndRelease firing JobReleased:
// MarkJobAsReleased.
func (d *Driver) Release(ctx context.Context, raw *queue.RawJob, delay time.Duration) error {
	if err := d.RedisDriver.Release(ctx, raw, delay); err != nil {
		return err
	}
	if j, ok := parse(raw.Reserved); ok {
		d.check(d.client.HSet(ctx, d.key(j.id()),
			"status", "pending",
			"payload", raw.Reserved,
			"updated_at", microtime(),
			"delay", int(delay/time.Second),
		).Err())
	}
	return nil
}

// Delete is RedisQueue::deleteReserved firing JobDeleted: the
// JobRepository::completed part of MarkJobAsComplete, which Horizon runs for
// failed jobs too. The rest of that listener and UpdateJobMetrics need to
// know whether the job failed, so they run on the worker's events.
func (d *Driver) Delete(ctx context.Context, raw *queue.RawJob) error {
	if err := d.RedisDriver.Delete(ctx, raw); err != nil {
		return err
	}
	if j, ok := parse(raw.Reserved); ok {
		d.completed(ctx, j, false)
	}
	return nil
}

func (d *Driver) processed(e events.Event) {
	j, ok := parse(e.Payload)
	if !ok {
		return
	}
	ctx := context.Background()

	if monitored := d.monitored(ctx, j.tags()); len(monitored) > 0 {
		d.remember(ctx, e.Queue, j, e.Payload)
	}

	runtime := formatFloat(math.Round(float64(e.Duration.Microseconds())/10) / 100)
	d.check(updateMetrics.Run(ctx, d.client,
		[]string{d.key("queue:" + e.Queue), d.key("measured_queues")}, runtime).Err())
	d.check(updateMetrics.Run(ctx, d.client,
		[]string{d.key("job:" + j.DisplayName), d.key("measured_jobs")}, runtime).Err())
}

func (d *Driver) failed(e events.Event) {
	j, ok := parse(e.Payload)
	if !ok {
		return
	}
	ctx := context.Background()
	if j.RetryOf != "" {
		d.updateRetryParent(ctx, j, true)
	}

	id := j.id()
	exception := ""
	if e.Error != nil {
		exception = fmt.Sprintf("%+v", e.Error)
	}
	now := time.Now()
	_, err := d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		d.storeJobReference(ctx, pipe, "failed_jobs", id, now)
		d.storeJobReference(ctx, pipe, "recent_failed_jobs", id, now)
		pipe.ZRem(ctx, d.key("pending_jobs"), id)
		pipe.ZRem(ctx, d.key("completed_jobs"), id)
		pipe.ZRem(ctx, d.key("silenced_jobs"), id)
		pipe.HSet(ctx, d.key(id),
			"id", id,
			"connection", d.cfg.Connection,
			"queue", e.Queue,
			"name", j.DisplayName,
			"status", "failed",
			"payload", e.Payload,
			"exception", exception,
			"context", "",
			"failed_at", microtime(),
		)
		pipe.ExpireAt(ctx, d.key(id), now.Add(time.Duration(d.cfg.Trim.Failed)*time.Minute))
		return nil
	})
	d.check(err)

	// StoreTagsForFailedJob
	_, err = d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, tag := range j.tags() {
			pipe.ZAdd(ctx, d.key("failed:"+tag), redis.Z{Score: unixFloat(time.Now()), Member: id})
			pipe.Expire(ctx, d.key("failed:"+tag), time.Duration(d.cfg.Trim.Failed)*time.Minute)
		}
		return nil
	})
	d.check(err)
}

// pushed is RedisJobRepository::pushed.
func (d *Driver) pushed(ctx context.Context, queueName string, j job, payload []byte) {
	id := j.id()
	now := time.Now()
	t := microtime()
	_, err := d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		d.storeJobReference(ctx, pipe, "recent_jobs", id, now)
		d.storeJobReference(ctx, pipe, "pending_jobs", id, now)
		pipe.HSet(ctx, d.key(id),
			"id", id,
			"connection", d.cfg.Connection,
			"queue", queueName,
			"name", j.DisplayName,
			"status", "pending",
			"payload", string(payload),
			"created_at", t,
			"updated_at", t,
		)
		pipe.ExpireAt(ctx, d.key(id), now.Add(time.Duration(d.cfg.Trim.Pending)*time.Minute))
		return nil
	})
	d.check(err)
}

// storeMonitoredTags is the StoreMonitoredTags listener.
func (d *Driver) storeMonitoredTags(ctx context.Context, j job) {
	monitored := d.monitored(ctx, j.tags())
	if len(monitored) == 0 {
		return
	}
	_, err := d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, tag := range monitored {
			pipe.ZAdd(ctx, d.key(tag), redis.Z{Score: unixFloat(time.Now()), Member: j.id()})
		}
		return nil
	})
	d.check(err)
}

// completed is RedisJobRepository::completed.
func (d *Driver) completed(ctx context.Context, j job, failed bool) {
	if j.RetryOf != "" {
		d.updateRetryParent(ctx, j, failed)
	}
	set := "completed_jobs"
	if j.Silenced {
		set = "silenced_jobs"
	}
	id := j.id()
	now := time.Now()
	_, err := d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		d.storeJobReference(ctx, pipe, set, id, now)
		pipe.ZRem(ctx, d.key("pending_jobs"), id)
		pipe.HSet(ctx, d.key(id), "status", "completed", "completed_at", microtime())
		pipe.ExpireAt(ctx, d.key(id), now.Add(time.Duration(d.cfg.Trim.Completed)*time.Minute))
		return nil
	})
	d.check(err)
}

// remember is RedisJobRepository::remember.
func (d *Driver) remember(ctx context.Context, queueName string, j job, payload string) {
	id := j.id()
	now := time.Now()
	_, err := d.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		d.storeJobReference(ctx, pipe, "monitored_jobs", id, now)
		pipe.HSet(ctx, d.key(id),
			"id", id,
			"connection", d.cfg.Connection,
			"queue", queueName,
			"name", j.DisplayName,
			"status", "completed",
			"payload", payload,
			"completed_at", microtime(),
		)
		pipe.ExpireAt(ctx, d.key(id), now.Add(time.Duration(d.cfg.Trim.Monitored)*time.Minute))
		return nil
	})
	d.check(err)
}

// updateRetryParent is RedisJobRepository::updateRetryInformationOnParent.
func (d *Driver) updateRetryParent(ctx context.Context, j job, failed bool) {
	retries, err := d.client.HGet(ctx, d.key(j.RetryOf), "retried_by").Result()
	if err != nil || retries == "" {
		return
	}
	var list []map[string]any
	if json.Unmarshal([]byte(retries), &list) != nil {
		return
	}
	status := "completed"
	if failed {
		status = "failed"
	}
	for _, r := range list {
		if r["id"] == j.id() {
			r["status"] = status
		}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return
	}
	d.check(d.client.HSet(ctx, d.key(j.RetryOf), "retried_by", string(b)).Err())
}

// monitored is RedisTagRepository::monitored.
func (d *Driver) monitored(ctx context.Context, tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	monitoring, err := d.client.SMembers(ctx, d.key("monitoring")).Result()
	if err != nil {
		d.check(err)
		return nil
	}
	var out []string
	for _, t := range tags {
		for _, m := range monitoring {
			if t == m {
				out = append(out, t)
				break
			}
		}
	}
	return out
}

func (d *Driver) storeJobReference(ctx context.Context, pipe redis.Pipeliner, set, id string, now time.Time) {
	pipe.ZAdd(ctx, d.key(set), redis.Z{Score: -unixFloat(now), Member: id})
}

func (d *Driver) key(k string) string { return d.cfg.Prefix + k }

func (d *Driver) check(err error) {
	if err != nil && !errors.Is(err, redis.Nil) {
		d.cfg.Logger.Error("horizon: write failed", "error", err)
	}
}

// updateMetrics is Horizon's LuaScripts::updateMetrics.
var updateMetrics = redis.NewScript(`
redis.call('hsetnx', KEYS[1], 'throughput', 0)

redis.call('sadd', KEYS[2], KEYS[1])

local hash = redis.call('hmget', KEYS[1], 'throughput', 'runtime')

local throughput = hash[1] + 1
local runtime = 0

if hash[2] then
    runtime = ((hash[1] * tonumber(hash[2])) + tonumber(ARGV[1])) / throughput
else
    runtime = tonumber(ARGV[1])
end

redis.call('hmset', KEYS[1], 'throughput', throughput, 'runtime', runtime)
`)

// job holds the payload keys Horizon's JobPayload reads.
type job struct {
	UUID        string          `json:"uuid"`
	ID          json.RawMessage `json:"id"`
	DisplayName string          `json:"displayName"`
	Tags        json.RawMessage `json:"tags"`
	Silenced    bool            `json:"silenced"`
	RetryOf     string          `json:"retry_of"`
}

func parse(payload string) (job, bool) {
	var j job
	if payload == "" || json.Unmarshal([]byte(payload), &j) != nil {
		return j, false
	}
	return j, j.id() != ""
}

// id is JobPayload::id: the uuid, else the id.
func (j job) id() string {
	if j.UUID != "" {
		return j.UUID
	}
	var s string
	if json.Unmarshal(j.ID, &s) == nil {
		return s
	}
	return string(j.ID)
}

// tags reads "tags", which Redis' cjson turns from [] into {} on reserve.
func (j job) tags() []string {
	var tags []string
	_ = json.Unmarshal(j.Tags, &tags)
	return tags
}

// prepare adds the keys Horizon's createPayloadArray and JobPayload::prepare
// add: "id" set to the uuid, then type, tags, silenced and pushedAt. Jobs
// from Go are always of type "job" and never silenced, and their tags are the
// ones in the payload.
func prepare(payload []byte) ([]byte, job, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, job{}, err
	}
	var j job
	if err := json.Unmarshal(payload, &j); err != nil {
		return nil, job{}, err
	}
	tags := j.tags()
	if tags == nil {
		tags = []string{}
	}
	set := func(k string, v any) {
		b, _ := json.Marshal(v)
		fields[k] = b
	}
	if j.UUID != "" {
		set("id", j.UUID)
	}
	set("type", "job")
	set("tags", tags)
	set("silenced", false)
	set("pushedAt", microtime())

	out, err := json.Marshal(fields)
	if err != nil {
		return nil, job{}, err
	}
	j.ID, _ = json.Marshal(j.id())
	j.Tags, _ = json.Marshal(tags)
	return out, j, nil
}

func unixFloat(t time.Time) float64 { return float64(t.UnixMicro()) / 1e6 }

// microtime is PHP's str_replace(',', '.', microtime(true)): a float string
// with PHP's default 14 significant digits.
func microtime() string {
	return formatFloat(math.Round(unixFloat(time.Now())*1e4) / 1e4)
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
