// Package cache reads and writes a Laravel application's cache the way
// Laravel's "redis" and "database" cache stores do, so a Go worker can see
// the signals Laravel keeps there: queue:restart, queue:pause, the
// maxExceptions counter and ShouldBeUnique locks.
package cache

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Store is the part of a Laravel cache store this module needs. Keys are
// given without the cache prefix, as with Laravel's Cache facade.
type Store interface {
	// Get returns the value decoded from PHP's serialize format, or nil when
	// the key is missing or expired.
	Get(ctx context.Context, key string) (any, error)
	Put(ctx context.Context, key string, value any, ttl time.Duration) error
	// Increment adds one to the value and returns the result, like
	// Cache::increment. The database store returns 0 for a missing key, as
	// Laravel's does.
	Increment(ctx context.Context, key string) (int64, error)
	Forget(ctx context.Context, key string) error
	// ReleaseLock releases the lock called name. With an owner it is only
	// released while that owner holds it, like Lock::release. With "" it is
	// released whoever holds it, like Lock::forceRelease.
	ReleaseLock(ctx context.Context, name, owner string) error
}

// toInt converts a cached value the way PHP's (int) does for the numeric
// values Laravel increments. ok is false for anything is_numeric rejects.
func toInt(v any) (n int64, ok bool) {
	switch v := v.(type) {
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return int64(f), true
		}
	}
	return 0, false
}
