// Command gonative is the laravel-queue-go side of the native format interop run.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/nativequeue"
)

func main() {
	mode, name := os.Args[1], os.Args[2]
	ctx := context.Background()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6391", ContextTimeoutEnabled: true})
	q := nativequeue.New(rdb, 0)

	switch mode {
	case "dispatch":
		jobs := []struct {
			name  string
			data  any
			delay time.Duration
		}{
			{"interop.Simple", map[string]any{"message": "hello", "count": 42, "flag": true, "missing": nil}, 0},
			{"interop.Nested", map[string]any{
				"name":   "Zoë 😀",
				"ints":   []int64{1, -2, math.MaxInt64, math.MinInt64},
				"floats": []float64{0.1, 1e25, 1e-5, 3.0, -0.25},
				"tags":   map[string]string{"a": "1", "b": "2"},
				"items":  []map[string]any{{"sku": "A-1", "qty": 2}, {"sku": "B-2", "qty": 0}},
				"meta":   map[string]any{"deep": map[string]any{"list": []any{1, "two", nil, true}}},
			}, 0},
			{"interop.Flaky", map[string]any{"key": "flaky-1"}, 0},
			{"interop.Simple", map[string]any{"message": "delayed", "count": 7, "flag": false, "missing": nil}, 2 * time.Second},
		}
		for _, j := range jobs {
			if _, err := q.Dispatch(ctx, name, j.name, j.data, j.delay); err != nil {
				log.Fatal(err)
			}
		}
	case "work", "work-one":
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		record := func(ctx context.Context, job string, data any) error {
			b, err := json.Marshal(map[string]any{"job": job, "data": data})
			if err != nil {
				return err
			}
			if mode == "work-one" {
				defer cancel()
			}
			return rdb.RPush(ctx, "interop:native", b).Err()
		}
		raw := func(job string) nativequeue.Handler {
			return func(ctx context.Context, j *nativequeue.Job) error { return record(ctx, job, j.Data) }
		}
		w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{Queues: []string{name}, Tries: 3})
		w.Register("interop.Simple", raw("simple"))
		w.Register("interop.Nested", raw("nested"))
		w.Register("interop.Flaky", func(ctx context.Context, j *nativequeue.Job) error {
			if j.Attempts < 2 {
				return errors.New("first attempt fails")
			}
			var data struct {
				Key string `json:"key"`
			}
			if err := json.Unmarshal(j.Data, &data); err != nil {
				return err
			}
			return record(ctx, "flaky", map[string]any{"key": data.Key, "attempts": j.Attempts})
		})
		if err := w.Run(ctx); err != nil && ctx.Err() == nil {
			log.Fatal(err)
		}
	}
}
