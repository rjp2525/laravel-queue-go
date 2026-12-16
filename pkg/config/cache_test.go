package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFromEnvCacheDefaults(t *testing.T) {
	t.Setenv("APP_NAME", "My Shop")

	c := FromEnv()
	assert.Equal(t, "database", c.CacheStore)
	assert.Equal(t, "my-shop-cache-", c.CachePrefix)
	assert.Equal(t, 1, c.RedisCacheDB)

	t.Setenv("LARAVEL_VERSION", "11")
	assert.Equal(t, "my_shop_cache_", FromEnv().CachePrefix)
}

func TestFromEnvCacheSettings(t *testing.T) {
	t.Setenv("CACHE_STORE", "redis")
	t.Setenv("CACHE_PREFIX", "")
	t.Setenv("REDIS_CACHE_DB", "4")

	c := FromEnv()
	assert.Equal(t, "redis", c.CacheStore)
	assert.Empty(t, c.CachePrefix, "an empty CACHE_PREFIX means no prefix")
	assert.Equal(t, 4, c.RedisCacheDB)
}

func TestFromEnvCacheDriverBeforeLaravel11(t *testing.T) {
	t.Setenv("CACHE_DRIVER", "redis")
	assert.Equal(t, "redis", FromEnv().CacheStore)
}
