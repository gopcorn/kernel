// kernel/health.go

package kernel

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"
)

// WithReadinessCheck adds a dependency check for /readyz, for example a
// database ping. The kernel reports not ready while any check fails.
func WithReadinessCheck(name string, check func(ctx context.Context) error) Option {
	return func(k *Kernel) { k.checks = append(k.checks, namedCheck{name, check}) }
}

// AddReadinessCheck adds a /readyz check after New, for a part that only exists
// later (for example the socket to the features processes). Call it before Start.
func (k *Kernel) AddReadinessCheck(name string, check func(ctx context.Context) error) {
	k.checks = append(k.checks, namedCheck{name, check})
}

type namedCheck struct {
	name string
	fn   func(ctx context.Context) error
}

// Drain makes /readyz answer 503 so a load balancer stops sending new work.
// Requests already running are not touched. Call it when shutdown begins,
// wait a moment for the balancer to notice, then shut the server down.
func (k *Kernel) Drain() {
	k.draining.Store(true)
	if k.runners != nil {
		k.runners.Cancel() // runners stop as soon as the kernel starts to drain
	}
}

// Draining reports whether Drain was called.
func (k *Kernel) Draining() bool { return k.draining.Load() }

// healthz is liveness: the process is up and serving. It checks nothing else,
// so a slow database never makes an orchestrator restart a healthy process.
func (k *Kernel) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz is readiness: should traffic be sent here right now?
func (k *Kernel) readyz(w http.ResponseWriter, r *http.Request) {
	switch {
	case !k.ready.Load():
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "starting"})
		return
	case k.draining.Load():
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "draining"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	var mu sync.Mutex
	var failing []string
	var wg sync.WaitGroup
	for _, c := range k.checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.fn(ctx); err != nil {
				k.log.WarnContext(ctx, "readiness check failed", "check", c.name, "err", err)
				mu.Lock()
				failing = append(failing, c.name)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	failing = append(failing, k.runnerProblems()...)
	if len(failing) > 0 {
		sort.Strings(failing)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not ready", "failing": failing})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}
