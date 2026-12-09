// kernel/ratelimit.go

package kernel

import (
	"math"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Rule is a token bucket: PerSecond tokens are added each second up to Burst,
// and each request takes one. PerSecond <= 0 means "no limit".
type Rule struct {
	PerSecond float64
	Burst     int
}

// RateLimits limits requests that arrive over HTTP, per caller and per
// operation. A caller is the signed-in subject, or the remote address when
// nobody is signed in. Calls between features are not limited.
type RateLimits struct {
	Default Rule            // applies to every operation without its own rule
	Ops     map[string]Rule // "feature.op" -> rule

	// A tenant's quota: requests per second across every operation, shared by
	// all of that tenant's users. PerTenant applies to every tenant without its
	// own rule in Tenants. Only callers with a tenant are counted.
	PerTenant Rule
	Tenants   map[string]Rule
}

// WithRateLimits turns rate limiting on. A request over its limit gets 429
// with a Retry-After header, and never reaches Dispatch.
func WithRateLimits(r RateLimits) Option {
	return func(k *Kernel) { k.limiter.Store(newLimiter(r, k)) }
}

type bucket struct {
	tokens float64
	last   time.Time
}

type limiter struct {
	k      *Kernel
	limits RateLimits

	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time
}

const maxBuckets = 200_000

func newLimiter0(l RateLimits, k *Kernel) *limiter { return newLimiter(l, k) }

func newLimiter(l RateLimits, k *Kernel) *limiter {
	return &limiter{k: k, limits: l, buckets: map[string]*bucket{}}
}

// allowTenant takes one token from the tenant's quota.
func (l *limiter) allowTenant(tenant string) (bool, time.Duration) {
	rule := l.limits.PerTenant
	if r, ok := l.limits.Tenants[tenant]; ok {
		rule = r
	}
	return l.take("\x00tenant", tenant, rule)
}

func (l *limiter) rule(op string) Rule {
	if r, ok := l.limits.Ops[op]; ok {
		return r
	}
	return l.limits.Default
}

// allow takes one token for (op, who). When there is none it says how long to wait.
func (l *limiter) allow(op, who string) (bool, time.Duration) {
	return l.take(op, who, l.rule(op))
}

func (l *limiter) take(op, who string, rule Rule) (bool, time.Duration) {
	if rule.PerSecond <= 0 {
		return true, 0
	}
	burst := float64(rule.Burst)
	if burst < 1 {
		burst = 1
	}
	now := l.k.now()

	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(now)

	key := op + "\x00" + who
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= maxBuckets {
			return true, 0 // out of memory budget: fail open rather than refuse everyone
		}
		b = &bucket{tokens: burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(burst, b.tokens+now.Sub(b.last).Seconds()*rule.PerSecond)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / rule.PerSecond * float64(time.Second))
	return false, wait
}

// sweep forgets buckets that have been idle long enough to be full again. It
// runs at most once a minute, with the lock held.
func (l *limiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < time.Minute {
		return
	}
	l.lastSweep = now
	for key, b := range l.buckets {
		if now.Sub(b.last) > 10*time.Minute {
			delete(l.buckets, key)
		}
	}
}

// callerKey names who a request is from, for limiting.
func callerKey(c sdk.Caller, remote string) string {
	if c.Kind == sdk.EndUser || c.Kind == sdk.Operator {
		return "u:" + c.Subject
	}
	return "ip:" + remote
}
