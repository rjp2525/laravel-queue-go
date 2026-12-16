package queue

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePopRedis answers the pop and migrate scripts from in-memory lists and
// records which notify keys Pop blocked on.
type fakePopRedis struct {
	redis.Cmdable
	ready   map[string][]string
	blocked []string
}

func (f *fakePopRedis) EvalSha(_ context.Context, _ string, keys []string, _ ...any) *redis.Cmd {
	if !strings.HasSuffix(keys[1], ":reserved") {
		return redis.NewCmdResult(nil, nil) // migrate
	}
	jobs := f.ready[keys[0]]
	if len(jobs) == 0 {
		return redis.NewCmdResult([]any{nil, nil}, nil)
	}
	f.ready[keys[0]] = jobs[1:]
	return redis.NewCmdResult([]any{jobs[0], jobs[0]}, nil)
}

func (f *fakePopRedis) BLPop(_ context.Context, _ time.Duration, keys ...string) *redis.StringSliceCmd {
	f.blocked = append(f.blocked, keys...)
	return redis.NewStringSliceResult(nil, redis.Nil)
}

func TestPopChecksQueuesInOrder(t *testing.T) {
	fake := &fakePopRedis{ready: map[string][]string{}}
	d := NewRedisDriver(fake, RedisDriverConfig{Prefix: "t_"})
	fake.ready[d.keys.Ready("low")] = []string{"low-1"}
	fake.ready[d.keys.Ready("high")] = []string{"high-1", "high-2"}

	var got []string
	for range 4 {
		raw, err := d.Pop(context.Background(), "high,low")
		require.NoError(t, err)
		if raw == nil {
			got = append(got, "")
			continue
		}
		got = append(got, raw.Queue+":"+raw.Body)
	}
	assert.Equal(t, []string{"high:high-1", "high:high-2", "low:low-1", ""}, got)
}

func TestPopBlocksOnlyOnFirstQueueLikeLaravel(t *testing.T) {
	fake := &fakePopRedis{ready: map[string][]string{}}
	d := NewRedisDriver(fake, RedisDriverConfig{Prefix: "t_", BlockFor: time.Second})
	ctx := context.Background()
	fake.ready[d.keys.Ready("low")] = []string{"low-1"}

	raw, err := d.Pop(ctx, "high,low")
	require.NoError(t, err)
	require.NotNil(t, raw)
	assert.Equal(t, "low", raw.Queue)
	assert.Equal(t, []string{d.keys.Notify("high")}, fake.blocked)

	// Right after a lower queue had a job Laravel skips the block once.
	raw, err = d.Pop(ctx, "high,low")
	require.NoError(t, err)
	assert.Nil(t, raw)
	assert.Len(t, fake.blocked, 1)

	_, err = d.Pop(ctx, "high,low")
	require.NoError(t, err)
	assert.Equal(t, []string{d.keys.Notify("high"), d.keys.Notify("high")}, fake.blocked)
}
