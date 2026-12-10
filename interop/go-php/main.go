// Command gophp is the Go side of the PHP <-> laravel-queue-go interop run.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

const prefix = "laravel-database-"

func main() {
	mode, q := os.Args[1], os.Args[2]
	ctx := context.Background()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6391"})
	driver := queue.NewRedisDriver(rdb, queue.RedisDriverConfig{Prefix: prefix, RetryAfter: 90 * time.Second})
	enc, err := queue.NewEncrypter(os.Getenv("APP_KEY"), "aes-256-cbc")
	if err != nil {
		log.Fatal(err)
	}
	switch mode {
	case "consume":
		consume(ctx, rdb, driver, enc, q)
	case "produce":
		produce(ctx, driver, enc, q)
	}
}

func record(ctx context.Context, rdb *redis.Client, job string, data map[string]any) error {
	b, err := json.Marshal(map[string]any{"job": job, "data": data})
	if err != nil {
		return err
	}
	return rdb.RPush(ctx, prefix+"interop:results", b).Err()
}

func consume(ctx context.Context, rdb *redis.Client, driver *queue.RedisDriver, enc *queue.Encrypter, q string) {
	mgr := queue.NewManager(driver)
	mgr.Register(`App\Jobs\SimpleJob`, func(ctx context.Context, j *queue.Job) error {
		p := j.Data().Properties
		if err := continueChain(ctx, driver, j); err != nil {
			return err
		}
		return record(ctx, rdb, "simple", map[string]any{"message": p["message"], "count": p["count"], "flag": p["flag"], "missing": p["missing"]})
	})
	mgr.Register(`App\Jobs\NestedJob`, func(ctx context.Context, j *queue.Job) error {
		payload := j.Data().Properties["payload"]
		s, err := phpserialize.Encode(payload)
		if err != nil {
			return err
		}
		return record(ctx, rdb, "nested", map[string]any{"payload": toJSON(payload), "serialized": s})
	})
	mgr.Register(`App\Jobs\ObjectJob`, func(ctx context.Context, j *queue.Job) error {
		p := j.Data().Properties
		addr := p["address"].(*phpserialize.Object).Properties
		return record(ctx, rdb, "object", map[string]any{
			"address": map[string]any{"city": addr["city"], "country": addr["country"], "lines": toJSON(addr["lines"])},
			"status":  strings.ToLower(p["status"].(*phpserialize.Enum).CaseName),
			"size":    p["size"].(*phpserialize.Enum).CaseName,
			"note":    p["note"],
			"ratio":   p["ratio"],
		})
	})
	mgr.Register(`App\Jobs\ModelJob`, func(ctx context.Context, j *queue.Job) error {
		user, users := j.GetModelID("user"), j.GetModelID("users")
		return record(ctx, rdb, "model", map[string]any{
			"user":  []any{user.Class, user.ID},
			"users": []any{cmp.Or(users.CollectionClass, new(`Illuminate\Database\Eloquent\Collection`)), toJSON(users.ID)},
		})
	})
	mgr.Register(`App\Jobs\EncryptedJob`, func(ctx context.Context, j *queue.Job) error {
		return record(ctx, rdb, "encrypted", map[string]any{"secret": j.GetString("secret")})
	})
	mgr.Register(`App\Jobs\FlakyJob`, func(ctx context.Context, j *queue.Job) error {
		if j.Attempts() < 2 {
			return fmt.Errorf("first attempt fails")
		}
		return record(ctx, rdb, "flaky", map[string]any{"key": j.GetString("key"), "attempts": j.Attempts()})
	})
	w := mgr.Worker(queue.WorkerOptions{Queue: q, StopOnEmpty: true, Sleep: 100 * time.Millisecond, Encrypter: enc})
	if err := w.Run(ctx); err != nil {
		log.Fatal(err)
	}
}

// continueChain does what Laravel's CallQueuedHandler does after a chained job succeeds.
func continueChain(ctx context.Context, driver *queue.RedisDriver, j *queue.Job) error {
	chained := j.ChainedJobs()
	if len(chained) == 0 {
		return nil
	}
	v, err := phpserialize.Decode(chained[0])
	if err != nil {
		return err
	}
	next := v.(*phpserialize.Object)
	rest := &phpserialize.Array{}
	for i, c := range chained[1:] {
		rest.Keys = append(rest.Keys, int64(i))
		rest.Values = append(rest.Values, c)
	}
	next.Properties["chained"] = rest
	next.Properties["chainQueue"] = j.Data().Properties["chainQueue"]
	next.Properties["chainConnection"] = j.Data().Properties["chainConnection"]
	cmd, err := phpserialize.Encode(next)
	if err != nil {
		return err
	}
	body, err := json.Marshal(queue.NewPayload(next.ClassName, cmd))
	if err != nil {
		return err
	}
	q, _ := next.Properties["queue"].(string)
	if q == "" {
		q, _ = j.Data().Properties["chainQueue"].(string)
	}
	_, err = driver.Push(ctx, q, body)
	return err
}

func toJSON(v any) any {
	switch x := v.(type) {
	case *phpserialize.Array:
		if x.Len() > 0 && !x.IsSequential() {
			m := map[string]any{}
			for i, k := range x.Keys {
				m[fmt.Sprint(k)] = toJSON(x.Values[i])
			}
			return m
		}
		out := make([]any, x.Len())
		for i, val := range x.Values {
			out[i] = toJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = toJSON(val)
		}
		return out
	}
	return v
}

func produce(ctx context.Context, driver *queue.RedisDriver, enc *queue.Encrypter, q string) {
	d := queue.NewDispatcher(driver, queue.WithDefaultQueue(q))
	encD := queue.NewDispatcher(driver, queue.WithDefaultQueue(q), queue.WithEncrypter(enc))
	must := func(err error) {
		if err != nil {
			log.Fatal(err)
		}
	}
	must(d.Dispatch(ctx, `App\Jobs\SimpleJob`, map[string]any{"message": "hello", "count": 42, "flag": true, "missing": nil}))
	must(d.Later(ctx, 2*time.Second, `App\Jobs\SimpleJob`, map[string]any{"message": "delayed", "count": 7, "flag": false, "missing": nil}))
	must(d.Dispatch(ctx, `App\Jobs\NestedJob`, map[string]any{"payload": nested()}))
	must(d.Dispatch(ctx, `App\Jobs\ObjectJob`, map[string]any{
		"address": &phpserialize.Object{ClassName: `App\Support\Address`, Properties: map[string]any{
			"city": "Montréal", "\x00*\x00country": "CA", "\x00App\\Support\\Address\x00lines": []any{"1 Rue", "Apt 2"},
		}},
		"status":                       &phpserialize.Enum{ClassName: `App\Enums\Status`, CaseName: "Archived"},
		"size":                         &phpserialize.Enum{ClassName: `App\Enums\Size`, CaseName: "Large"},
		"\x00*\x00note":                "from constructor",
		"\x00App\\Jobs\\ObjectJob\x00ratio": 2.5,
	}))
	must(d.Dispatch(ctx, `App\Jobs\ModelJob`, map[string]any{
		"user":  (&phpserialize.ModelIdentifier{Class: `App\Models\User`, ID: 1, Connection: "sqlite"}).ToObject(),
		"users": (&phpserialize.ModelIdentifier{Class: `App\Models\User`, ID: []any{2, 3}, Connection: "sqlite", CollectionClass: new(`Illuminate\Database\Eloquent\Collection`)}).ToObject(),
	}))
	must(encD.Dispatch(ctx, `App\Jobs\EncryptedJob`, map[string]any{"secret": "s3cr3t ✓"}))
	must(d.Dispatch(ctx, `App\Jobs\FlakyJob`, map[string]any{"key": "flaky-1"}, queue.WithMaxTries(3)))
	must(d.DispatchWithOptions(ctx, queue.DispatchOptions{
		Job:   `App\Jobs\SimpleJob`,
		Args:  map[string]any{"message": "chain-1", "count": 1, "flag": true, "missing": nil},
		Chain: []queue.ChainedJob{{Job: `App\Jobs\SimpleJob`, Args: map[string]any{"message": "chain-2", "count": 2, "flag": true, "missing": nil}}},
	}))
}

func nested() *phpserialize.Array {
	a := &phpserialize.Array{}
	add := func(k, v any) { a.Keys = append(a.Keys, k); a.Values = append(a.Values, v) }
	list := func(vs ...any) *phpserialize.Array {
		l := &phpserialize.Array{}
		for i, v := range vs {
			l.Keys, l.Values = append(l.Keys, int64(i)), append(l.Values, v)
		}
		return l
	}
	negZero := 0.0
	negZero = -negZero
	add("name", "Zoë 😀")
	add("nul", "a\x00b")
	add("ints", list(int64(1), int64(-2), int64(9223372036854775807), int64(-9223372036854775808)))
	add("floats", list(0.1, 1e25, negZero, 1e-5, 3.0, 0.0001, 1e17, 123.456))
	add("bools", list(true, false))
	add("null", nil)
	add(int64(5), "int key")
	add("10", "numeric string key")
	add("007", "zero-padded string key")
	add("deep", map[string]any{"a": map[string]any{"b": map[string]any{"c": list(int64(1), int64(2), int64(3))}}})
	add("empty", list())
	add("sparse", &phpserialize.Array{Keys: []any{int64(3), int64(1)}, Values: []any{"x", "y"}})
	return a
}
