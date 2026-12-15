// kernel/ratelimit.go

package kernel

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Rule is a token bucket: PerSecond tokens are added each second up to Burst,
// and each request takes one. PerSecond <= 0 means "no limit".
type RateRule struct {
	PerSecond float64
	Burst     int
}

// RateLimits limits requests that arrive over HTTP, per caller and per
// operation. A caller is the signed-in subject, or the remote address when
// nobody is signed in. Calls between features are not limited.
type RateLimits struct {
	Default RateRule            // applies to every operation without its own rule
	Ops     map[string]RateRule // "feature.op" -> rule

	// A tenant's quota: requests per second across every operation, shared by
	// all of that tenant's users. PerTenant applies to every tenant without its
	// own rule in Tenants. Only callers with a tenant are counted.
	PerTenant RateRule
	Tenants   map[string]RateRule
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

// RateBackend keeps the counters of the rate limits outside the kernel, so that
// several kernels share them. Take removes one token from the bucket named key.
// The bucket refills perSecond tokens each second, up to burst. It reports
// whether it could take one. With ok false, wait says how long until a token is
// free. An error means the backend cannot be reached: the kernel then uses its
// own counters for that call.
type RateBackend interface {
	Take(ctx context.Context, key string, perSecond float64, burst int) (ok bool, wait time.Duration, err error)
}

// WithRateBackend shares the rate limit counters through a backend, for
// example Redis. Use it with WithRateLimits and more than one kernel behind one
// load balancer.
func WithRateBackend(b RateBackend) Option { return func(k *Kernel) { k.rateBackend = b } }

// WithRateBackendFailClosed makes a call that cannot reach the rate backend
// fail with 503 and "rate_limit_unavailable", in place of the default, which is
// to limit with the kernel's own counters. Use it when a limit must hold across
// all kernels, at the cost that an outage of the backend becomes an outage of
// the API. Either way the failure is counted in kernel_rate_backend_failures_total.
func WithRateBackendFailClosed() Option { return func(k *Kernel) { k.rateFailClosed = true } }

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
func (l *limiter) allowTenant(tenant string) (ok bool, wait time.Duration, down bool) {
	rule := l.limits.PerTenant
	if r, ok := l.limits.Tenants[tenant]; ok {
		rule = r
	}
	return l.take("\x00tenant", tenant, rule)
}

func (l *limiter) rule(op string) RateRule {
	if r, ok := l.limits.Ops[op]; ok {
		return r
	}
	return l.limits.Default
}

// allow takes one token for (op, who). When there is none it says how long to wait.
func (l *limiter) allow(op, who string) (ok bool, wait time.Duration, down bool) {
	return l.take(op, who, l.rule(op))
}

// take reports down when the shared backend failed and the kernel is set to
// fail closed; the caller then answers 503.
func (l *limiter) take(op, who string, rule RateRule) (ok bool, wait time.Duration, down bool) {
	if rule.PerSecond <= 0 {
		return true, 0, false
	}
	if b := l.k.rateBackend; b != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		ok, wait, err := b.Take(ctx, op+"\x00"+who, rule.PerSecond, max(rule.Burst, 1))
		cancel()
		if err == nil {
			return ok, wait, false
		}
		l.k.rateBackendFailed(err)
		if l.k.rateFailClosed {
			return false, time.Second, true
		}
		// The backend is down: this kernel limits with its own counters until it is back.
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
			return true, 0, false // out of memory budget: fail open rather than refuse everyone
		}
		b = &bucket{tokens: burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(burst, b.tokens+now.Sub(b.last).Seconds()*rule.PerSecond)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0, false
	}
	wait = time.Duration((1 - b.tokens) / rule.PerSecond * float64(time.Second))
	return false, wait, false
}

// rateBackendFailed counts a failed call to the rate backend, and logs the
// first failure and then one more at most every 30 seconds, so an outage of the
// backend does not fill the log with one line for each request.
func (k *Kernel) rateBackendFailed(err error) {
	k.rateBackendFailures.Add(1)
	now := k.now().UnixNano()
	last := k.rateFailLogged.Load()
	if now-last < int64(30*time.Second) || !k.rateFailLogged.CompareAndSwap(last, now) {
		return
	}
	mode := "using local counters"
	if k.rateFailClosed {
		mode = "refusing requests with 503"
	}
	k.log.Warn("rate limit backend failed; "+mode, "err", err, "failures", k.rateBackendFailures.Load())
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
