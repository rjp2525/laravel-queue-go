package cache

import (
	"context"
	"database/sql/driver"
	"encoding/base64"
	"testing"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestStore(t *testing.T, d dialect.Dialect) (*DatabaseStore, *dbtest.Recorder) {
	t.Helper()
	db, rec := dbtest.Open()
	s, err := NewDatabaseStore(db, "app-cache-", WithDialect(d))
	require.NoError(t, err)
	return s, rec
}

func future() int64 { return time.Now().Add(time.Hour).Unix() }

func TestDatabaseStoreGet(t *testing.T) {
	ctx := context.Background()
	s, rec := newTestStore(t, dialect.SQLite)

	rec.QueueRows([]string{"value", "expiration"}, []driver.Value{"i:1734300000;", future()})
	v, err := s.Get(ctx, "illuminate:queue:restart")
	require.NoError(t, err)
	assert.Equal(t, int64(1734300000), v)
	assert.Equal(t, `SELECT value, expiration FROM cache WHERE "key" = ?`, rec.Last().Query)
	assert.Equal(t, []any{"app-cache-illuminate:queue:restart"}, rec.Last().Args)

	rec.QueueRows([]string{"value", "expiration"}, []driver.Value{"b:1;", time.Now().Unix() - 1})
	v, err = s.Get(ctx, "paused")
	require.NoError(t, err)
	assert.Nil(t, v, "expired")

	v, err = s.Get(ctx, "missing")
	require.NoError(t, err)
	assert.Nil(t, v)

	encoded := base64.StdEncoding.EncodeToString([]byte("s:3:\"a\x00b\";"))
	rec.QueueRows([]string{"value", "expiration"}, []driver.Value{encoded, future()})
	v, err = s.Get(ctx, "nul")
	require.NoError(t, err)
	assert.Equal(t, "a\x00b", v, "SQLite values with a NUL byte are base64-encoded")
}

func TestDatabaseStorePut(t *testing.T) {
	s, rec := newTestStore(t, dialect.MySQL)

	require.NoError(t, s.Put(context.Background(), "job-exceptions:u-1", 0, 24*time.Hour))

	calls := rec.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "DELETE FROM cache WHERE `key` = ?", calls[0].Query)
	assert.Equal(t, "INSERT INTO cache (`key`, value, expiration) VALUES (?, ?, ?)", calls[1].Query)
	assert.Equal(t, "app-cache-job-exceptions:u-1", calls[1].Args[0])
	assert.Equal(t, "i:0;", calls[1].Args[1])
	assert.InDelta(t, time.Now().Add(24*time.Hour).Unix(), calls[1].Args[2], 2)
	assert.Equal(t, 1, rec.Committed)
}

func TestDatabaseStoreIncrement(t *testing.T) {
	ctx := context.Background()
	s, rec := newTestStore(t, dialect.Postgres)

	rec.QueueRows([]string{"value"}, []driver.Value{"i:1;"})
	n, err := s.Increment(ctx, "job-exceptions:u-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	calls := rec.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, `SELECT value FROM cache WHERE "key" = $1 FOR UPDATE`, calls[0].Query)
	assert.Equal(t, `UPDATE cache SET value = $1 WHERE "key" = $2`, calls[1].Query)
	assert.Equal(t, []any{"i:2;", "app-cache-job-exceptions:u-1"}, calls[1].Args)

	n, err = s.Increment(ctx, "missing")
	require.NoError(t, err)
	assert.Zero(t, n, "Laravel's database store does not create the key")
}

func TestDatabaseStoreForgetAndReleaseLock(t *testing.T) {
	ctx := context.Background()
	s, rec := newTestStore(t, dialect.SQLServer)

	require.NoError(t, s.Forget(ctx, "k"))
	assert.Equal(t, dbtest.Call{Query: "DELETE FROM cache WHERE [key] = @p1", Args: []any{"app-cache-k"}}, rec.Last())

	require.NoError(t, s.ReleaseLock(ctx, "laravel_unique_job:A:1", "owner"))
	assert.Equal(t, dbtest.Call{
		Query: "DELETE FROM cache_locks WHERE [key] = @p1 AND owner = @p2",
		Args:  []any{"app-cache-laravel_unique_job:A:1", "owner"},
	}, rec.Last())

	require.NoError(t, s.ReleaseLock(ctx, "laravel_unique_job:A:1", ""))
	assert.Equal(t, "DELETE FROM cache_locks WHERE [key] = @p1", rec.Last().Query)
}

func TestNewDatabaseStoreValidatesTables(t *testing.T) {
	db, _ := dbtest.Open()
	_, err := NewDatabaseStore(db, "", WithTables("cache", "locks; drop"))
	assert.Error(t, err)
}
