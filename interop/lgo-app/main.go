// Command lgoapp is the Laravel Go side of the native format interop run.
package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"time"

	"go.laravel.com/queue"
	"go.laravel.com/queue/redisqueue"
)

func main() {
	mode, name := os.Args[1], os.Args[2]
	ctx := context.Background()
	q, err := queue.New(queue.Config{
		Default:     "redis",
		Connections: map[string]queue.Connection{"redis": {Driver: redisqueue.New(rdb, 0), Queue: name}},
		Jobs:        []any{Simple{}, Nested{}, Flaky{}},
	})
	if err != nil {
		log.Fatal(err)
	}
	switch mode {
	case "dispatch":
		for _, job := range []any{
			Simple{Message: "hello", Count: 42, Flag: true},
			Nested{
				Name:   "Zoë 😀",
				Ints:   []int64{1, -2, math.MaxInt64, math.MinInt64},
				Floats: []float64{0.1, 1e25, 1e-5, 3.0, -0.25},
				Tags:   map[string]string{"a": "1", "b": "2"},
				Items:  []Item{{"A-1", 2}, {"B-2", 0}},
				Meta:   map[string]any{"deep": map[string]any{"list": []any{1, "two", nil, true}}},
			},
			Flaky{Key: "flaky-1"},
		} {
			if _, err := q.Dispatch(ctx, job); err != nil {
				log.Fatal(err)
			}
		}
		if _, err := q.Delay(2*time.Second).Dispatch(ctx, Simple{Message: "delayed", Count: 7}); err != nil {
			log.Fatal(err)
		}
	case "dispatch-chain":
		link := func(n int64) Simple { return Simple{Message: fmt.Sprintf("chain-%d", n), Count: n, Flag: true} }
		if _, err := q.Chain(link(1), link(2), link(3)).Dispatch(ctx); err != nil {
			log.Fatal(err)
		}
	case "work":
		w, err := q.Worker("redis")
		if err != nil {
			log.Fatal(err)
		}
		for {
			job, err := w.Reserve(ctx, []string{name})
			if err != nil {
				log.Fatal(err)
			}
			if job == nil {
				return
			}
			if _, err := w.Process(ctx, job); err != nil {
				log.Fatal(err)
			}
		}
	}
}
