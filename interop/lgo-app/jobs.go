package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/redis/go-redis/v9"
	"go.laravel.com/queue"
)

var rdb = redis.NewClient(&redis.Options{Addr: "127.0.0.1:6391", ContextTimeoutEnabled: true})

func record(ctx context.Context, job string, data any) error {
	b, err := json.Marshal(map[string]any{"job": job, "data": data})
	if err != nil {
		return err
	}
	return rdb.RPush(ctx, "interop:native", b).Err()
}

type Simple struct {
	Message string  `json:"message"`
	Count   int64   `json:"count"`
	Flag    bool    `json:"flag"`
	Missing *string `json:"missing"`
}

func (Simple) JobName() string                  { return "interop.Simple" }
func (s Simple) Handle(ctx context.Context) error { return record(ctx, "simple", s) }

type Item struct {
	SKU string `json:"sku"`
	Qty int64  `json:"qty"`
}

type Nested struct {
	Name   string            `json:"name"`
	Ints   []int64           `json:"ints"`
	Floats []float64         `json:"floats"`
	Tags   map[string]string `json:"tags"`
	Items  []Item            `json:"items"`
	Meta   any               `json:"meta"`
}

func (Nested) JobName() string                  { return "interop.Nested" }
func (n Nested) Handle(ctx context.Context) error { return record(ctx, "nested", n) }

type Flaky struct {
	Key string `json:"key"`
}

func (Flaky) JobName() string            { return "interop.Flaky" }
func (Flaky) JobOptions() queue.Options { return queue.Options{Tries: 3} }
func (f Flaky) Handle(ctx context.Context) error {
	n := queue.AttemptOf(ctx).Number()
	if n < 2 {
		return errors.New("first attempt fails")
	}
	return record(ctx, "flaky", map[string]any{"key": f.Key, "attempts": n})
}
