package nativequeue

import "github.com/redis/go-redis/v9"

// The scripts match Laravel Go's redisqueue and Laravel Rust's redis driver,
// so workers of all three can share a queue.

const luaKeys = `
local available, delayed, reserved = KEYS[1], KEYS[2], KEYS[3]
local payloads, attempts, notify = KEYS[4], KEYS[5], KEYS[6]
`

var push = script(`
redis.call('hset', payloads, ARGV[1], ARGV[2])
if ARGV[3] then
	redis.call('zadd', delayed, ARGV[3], ARGV[1])
else
	redis.call('rpush', available, ARGV[1])
	redis.call('rpush', notify, 1)
end
`)

var bulk = script(`
for i = 1, #ARGV, 2 do
	redis.call('hset', payloads, ARGV[i], ARGV[i + 1])
	redis.call('rpush', available, ARGV[i])
	redis.call('rpush', notify, 1)
end
`)

// reserve moves due jobs onto the list a hundred at a time, then takes a
// lapsed reservation before an available job. ARGV[3] is '1' when the
// caller already popped this queue's notify token. Taking a lapsed job
// with that token puts one back, as Laravel Rust does, so the available
// job it announced still wakes a worker. Laravel Go drops it.
var reserve = script(`
local due = redis.call('zrangebyscore', delayed, '-inf', ARGV[1], 'limit', 0, 100)
if #due > 0 then
	redis.call('zremrangebyrank', delayed, 0, #due - 1)
	for _, id in ipairs(due) do
		redis.call('rpush', available, id)
		redis.call('rpush', notify, 1)
	end
end

local id = redis.call('zrangebyscore', reserved, '-inf', ARGV[1], 'limit', 0, 1)[1]
if id then
	if ARGV[3] == '1' and redis.call('llen', available) > redis.call('llen', notify) then
		redis.call('rpush', notify, 1)
	end
else
	id = redis.call('lpop', available)
	if not id then
		redis.call('del', notify)
		return false
	end
	if ARGV[3] ~= '1' then
		redis.call('lpop', notify)
	end
end

redis.call('zadd', reserved, ARGV[2], id)
return {id, redis.call('hincrby', attempts, id, 1), redis.call('hget', payloads, id)}
`)

// owned stops a script unless the job is still reserved with the attempts
// the worker read, so a worker whose reservation lapsed leaves the job alone.
const owned = `
if redis.call('hget', attempts, ARGV[1]) ~= ARGV[2] or not redis.call('zscore', reserved, ARGV[1]) then
	return 0
end
`

var renew = script(owned + `
redis.call('zadd', reserved, ARGV[3], ARGV[1])
return 1
`)

var remove = script(owned + `
redis.call('zrem', reserved, ARGV[1])
redis.call('hdel', payloads, ARGV[1])
redis.call('hdel', attempts, ARGV[1])
return 1
`)

var release = script(owned + `
redis.call('zrem', reserved, ARGV[1])
if ARGV[3] then
	redis.call('zadd', delayed, ARGV[3], ARGV[1])
else
	redis.call('rpush', available, ARGV[1])
	redis.call('rpush', notify, 1)
end
return 1
`)

func script(body string) *redis.Script {
	return redis.NewScript(luaKeys + body)
}
