// adapters/redis/ratelimit.go

package redis

import (
	"context"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// RateLimiter keeps token buckets in Redis (or Valkey), so that several kernels
// share one rate limit. It satisfies kernel.RateBackend.
//
// One round trip to Redis is added to each request that has a rate limit. If
// Redis cannot be reached, Take returns an error, and the kernel falls back to
// its own counters for that call.
type RateLimiter struct {
	rdb    *goredis.Client
	prefix string
}

// NewRateLimiter makes a limiter that stores its buckets under the prefix
// "kernel:rl:".
func NewRateLimiter(rdb *goredis.Client) *RateLimiter {
	return &RateLimiter{rdb: rdb, prefix: "kernel:rl:"}
}

// The bucket is one hash with the tokens and the time. The script uses the
// clock of Redis, so kernels with different clocks agree. It runs as one
// step, so two kernels cannot take the same token.
var takeScript = goredis.NewScript(`
local rate = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local d = redis.call('HMGET', KEYS[1], 'tokens', 'ts')
local tokens = tonumber(d[1])
local ts = tonumber(d[2])
if tokens == nil then tokens = burst; ts = now end
tokens = math.min(burst, tokens + (now - ts) / 1000 * rate)
local ok = 0
local wait = 0
if tokens >= 1 then
  tokens = tokens - 1
  ok = 1
else
  wait = math.ceil((1 - tokens) / rate * 1000)
end
redis.call('HSET', KEYS[1], 'tokens', tostring(tokens), 'ts', now)
redis.call('PEXPIRE', KEYS[1], math.ceil(burst / rate * 1000) * 2 + 1000)
return {ok, wait}
`)

// Take removes one token from the bucket named key.
func (l *RateLimiter) Take(ctx context.Context, key string, perSecond float64, burst int) (bool, time.Duration, error) {
	res, err := takeScript.Run(ctx, l.rdb, []string{l.prefix + key}, perSecond, burst).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	return res[0] == 1, time.Duration(res[1]) * time.Millisecond, nil
}
