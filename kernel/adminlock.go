// kernel/adminlock.go

package kernel

import (
	"net/http"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// AdminLockout limits repeated failed admin sign-ins from one address. After
// Failures failed attempts within Window, the address is blocked for Block:
// every admin request from it, also one with a good token, gets 429. A failed
// attempt also waits Delay before it is answered, which slows a guesser down.
//
// Behind a proxy all callers share the address of the proxy, so a block then
// affects every caller of the admin API. Block the admin routes in the proxy,
// or give the admin API its own address (see https://gopcorn.github.io/security/).
//
// The zero value is the default: 5 failures in 5 minutes, a block of 15
// minutes, and a delay of 250 ms. Failures below 0 turns the limit off.
type AdminLockout struct {
	Failures int
	Window   time.Duration
	Block    time.Duration
	Delay    time.Duration
}

func (l AdminLockout) filled() AdminLockout {
	if l.Failures == 0 {
		l.Failures = 5
	}
	if l.Window == 0 {
		l.Window = 5 * time.Minute
	}
	if l.Block == 0 {
		l.Block = 15 * time.Minute
	}
	if l.Delay == 0 {
		l.Delay = 250 * time.Millisecond
	}
	return l
}

// WithAdminLockout sets the limit on failed admin sign-ins.
func WithAdminLockout(l AdminLockout) Option {
	return func(k *Kernel) { k.lock.cfg = l.filled(); k.lock.set = true }
}

type lockEntry struct {
	fails        []time.Time
	blockedUntil time.Time
	announced    bool // the block is in the audit log already
}

type adminLock struct {
	cfg AdminLockout
	set bool

	mu      sync.Mutex
	entries map[string]*lockEntry

	delayed atomic.Int32 // failed sign-ins that are waiting out the delay now
}

const maxLockEntries = 10000

// maxDelayed is how many failed sign-ins may wait out the delay at once. A flood
// of bad tokens would otherwise hold one goroutine each for the whole delay.
// A failure over the cap is answered at once; it still counts toward the block.
const maxDelayed = 64

func (k *Kernel) lockCfg() AdminLockout {
	if !k.lock.set {
		return AdminLockout{}.filled()
	}
	return k.lock.cfg
}

// blockedUntil says whether an address is blocked, and until when.
func (k *Kernel) blockedUntil(addr string) (time.Time, bool) {
	if k.lockCfg().Failures < 0 {
		return time.Time{}, false
	}
	k.lock.mu.Lock()
	defer k.lock.mu.Unlock()
	e := k.lock.entries[addr]
	if e == nil || !k.now().Before(e.blockedUntil) {
		return time.Time{}, false
	}
	return e.blockedUntil, true
}

// failedSignIn records a failed attempt. It reports whether this attempt
// started a block.
func (k *Kernel) failedSignIn(addr string) (started bool) {
	cfg := k.lockCfg()
	if cfg.Failures < 0 {
		return false
	}
	now := k.now()
	k.lock.mu.Lock()
	defer k.lock.mu.Unlock()
	if k.lock.entries == nil {
		k.lock.entries = map[string]*lockEntry{}
	}
	if len(k.lock.entries) >= maxLockEntries { // forget the addresses that are not blocked
		for a, e := range k.lock.entries {
			if !now.Before(e.blockedUntil) {
				delete(k.lock.entries, a)
			}
		}
	}
	e := k.lock.entries[addr]
	if e == nil {
		e = &lockEntry{}
		k.lock.entries[addr] = e
	}
	cut := now.Add(-cfg.Window)
	keep := e.fails[:0]
	for _, t := range e.fails {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	e.fails = append(keep, now)
	if len(e.fails) >= cfg.Failures && !now.Before(e.blockedUntil) {
		e.blockedUntil, e.announced, e.fails = now.Add(cfg.Block), false, nil
		return true
	}
	return false
}

// blockedList returns the blocked addresses and when each block ends.
func (k *Kernel) blockedList() map[string]time.Time {
	out := map[string]time.Time{}
	k.lock.mu.Lock()
	defer k.lock.mu.Unlock()
	now := k.now()
	for a, e := range k.lock.entries {
		if now.Before(e.blockedUntil) {
			out[a] = e.blockedUntil
		}
	}
	return out
}

// refuseBlocked answers 429 when the address of the request is blocked. It
// reports whether it did. The first refusal of a block goes to the audit log.
func (k *Kernel) refuseBlocked(w http.ResponseWriter, r *http.Request) bool {
	until, blocked := k.blockedUntil(remoteHost(r))
	if !blocked {
		return false
	}
	k.lock.mu.Lock()
	e := k.lock.entries[remoteHost(r)]
	first := e != nil && !e.announced
	if e != nil {
		e.announced = true
	}
	k.lock.mu.Unlock()
	if first {
		k.audit(r.Context(), r, AuditEvent{Action: "admin.blocked", Outcome: "blocked", Detail: map[string]string{"until": until.UTC().Format(time.RFC3339)}})
	}
	wait := int(until.Sub(k.now()).Seconds()) + 1
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed sign-ins from this address; try again later"})
	return true
}

// takeDelaySlot reserves one of the maxDelayed places to wait in. It never blocks.
func (k *Kernel) takeDelaySlot() bool {
	for {
		n := k.lock.delayed.Load()
		if n >= maxDelayed {
			return false
		}
		if k.lock.delayed.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

// afterFailedSignIn runs when an admin request had no valid token: it records
// the failure, writes a line to the audit log when a block starts, and waits a
// little, so that guessing is slow.
func (k *Kernel) afterFailedSignIn(r *http.Request) {
	addr := remoteHost(r)
	if k.failedSignIn(addr) {
		k.audit(r.Context(), r, AuditEvent{Action: "admin.block", Outcome: "blocked", Detail: map[string]string{"after": strconv.Itoa(k.lockCfg().Failures) + " failed sign-ins"}})
	}
	if d := k.lockCfg().Delay; d > 0 && k.lockCfg().Failures >= 0 && k.takeDelaySlot() {
		time.Sleep(d)
		k.lock.delayed.Add(-1)
	}
}

// sortedKeys of a time map, for stable output.
func sortedAddrs(m map[string]time.Time) []string {
	out := make([]string, 0, len(m))
	for a := range m {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}
