// kernel/breaker.go

package kernel

import (
	"sync"
	"time"
)

// CircuitBreaker stops sending requests to a feature that keeps failing, so a
// broken feature answers fast with 503 instead of tying up workers, and gets a
// quiet moment to recover.
//
// The circuit is closed while the feature works. When at least MinRequests of
// the last Window calls have been made and FailureRatio or more of them failed
// (status 500 and above), it opens for Cooldown. Then one probe request is let
// through (half open): if it succeeds the circuit closes, if not it opens again.
type CircuitBreaker struct {
	Window       int           // how many recent results to remember (default 20)
	MinRequests  int           // do not judge before this many results (default 10)
	FailureRatio float64       // open at this share of failures (default 0.5)
	Cooldown     time.Duration // how long to stay open (default 30s)
}

func (c *CircuitBreaker) fill() {
	if c.Window <= 0 {
		c.Window = 20
	}
	if c.MinRequests <= 0 {
		c.MinRequests = 10
	}
	if c.MinRequests > c.Window {
		c.MinRequests = c.Window
	}
	if c.FailureRatio <= 0 || c.FailureRatio > 1 {
		c.FailureRatio = 0.5
	}
	if c.Cooldown <= 0 {
		c.Cooldown = 30 * time.Second
	}
}

// WithCircuitBreaker turns on a circuit per feature.
func WithCircuitBreaker(c CircuitBreaker) Option {
	return func(k *Kernel) {
		c.fill()
		k.breakers = &breakerSet{k: k, cfg: c, m: map[string]*circuit{}}
	}
}

type circuitState int

const (
	circuitClosed circuitState = iota
	circuitOpen
	circuitHalfOpen
)

func (s circuitState) String() string {
	return [...]string{"closed", "open", "half-open"}[s]
}

type circuit struct {
	state    circuitState
	results  []bool // ring of recent results; true = failed
	next     int
	filled   int
	openedAt time.Time
	probing  bool // a half-open probe is in flight
}

type breakerSet struct {
	k   *Kernel
	cfg CircuitBreaker

	mu sync.Mutex
	m  map[string]*circuit
}

func (b *breakerSet) get(feature string) *circuit {
	c := b.m[feature]
	if c == nil {
		c = &circuit{results: make([]bool, b.cfg.Window)}
		b.m[feature] = c
	}
	return c
}

// allow says whether a request may run now. If not, it says how long until
// the circuit may let a probe through.
func (b *breakerSet) allow(feature string) (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.get(feature)
	switch c.state {
	case circuitOpen:
		wait := b.cfg.Cooldown - b.k.now().Sub(c.openedAt)
		if wait > 0 {
			return false, wait
		}
		c.state, c.probing = circuitHalfOpen, true // this request is the probe
		return true, 0
	case circuitHalfOpen:
		if c.probing {
			return false, time.Second // one probe at a time
		}
		c.probing = true
		return true, 0
	}
	return true, 0
}

// record notes how a request that was allowed went.
func (b *breakerSet) record(feature string, failed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.get(feature)
	switch c.state {
	case circuitHalfOpen:
		c.probing = false
		if failed {
			c.state, c.openedAt = circuitOpen, b.k.now()
			return
		}
		*c = circuit{results: make([]bool, b.cfg.Window)} // recovered: start with a clean slate
		return
	case circuitOpen:
		return // a request that was already running when the circuit opened
	}
	c.results[c.next] = failed
	c.next = (c.next + 1) % len(c.results)
	if c.filled < len(c.results) {
		c.filled++
	}
	if c.filled < b.cfg.MinRequests {
		return
	}
	failures := 0
	for i := 0; i < c.filled; i++ {
		if c.results[i] {
			failures++
		}
	}
	if float64(failures)/float64(c.filled) >= b.cfg.FailureRatio {
		c.state, c.openedAt = circuitOpen, b.k.now()
		b.k.log.Warn("circuit opened", "feature", feature, "failures", failures, "of", c.filled, "cooldown", b.cfg.Cooldown)
	}
}

// states is a snapshot for the admin API and metrics.
func (b *breakerSet) states() map[string]circuitState {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]circuitState, len(b.m))
	for name, c := range b.m {
		out[name] = c.state
	}
	return out
}
