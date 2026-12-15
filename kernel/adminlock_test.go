// kernel/adminlock_test.go

package kernel

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func lockEnv(t *testing.T, l AdminLockout) (moreEnv, *time.Time) {
	t.Helper()
	e := newMoreEnv(t, WithAdminLockout(l))
	clock := time.Now()
	e.k.now = func() time.Time { return clock }
	return e, &clock
}

func (e moreEnv) from(addr, method, path, token string) (int, string, string) {
	r := httptest.NewRequest(method, path, strings.NewReader(""))
	r.RemoteAddr = addr + ":5555"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.k.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String(), w.Header().Get("Retry-After")
}

func TestAddressIsBlockedAfterRepeatedFailedSignIns(t *testing.T) {
	e, clock := lockEnv(t, AdminLockout{Failures: 3, Window: time.Minute, Block: 10 * time.Minute, Delay: time.Millisecond})
	for i := 0; i < 3; i++ {
		if c, _, _ := e.from("203.0.113.9", "GET", "/admin/features", "wrong"); c != 401 {
			t.Fatalf("attempt %d: %d", i, c)
		}
	}
	// Now blocked: even a good token gets 429, with a Retry-After.
	c, _, retry := e.from("203.0.113.9", "GET", "/admin/features", adminTok)
	if c != 429 || retry == "" {
		t.Fatalf("a blocked address must get 429 with Retry-After: %d %q", c, retry)
	}
	if c, _, _ := e.from("203.0.113.9", "GET", "/admin/whoami", adminTok); c != 429 {
		t.Fatalf("whoami too: %d", c)
	}
	// Another address is not affected.
	if c, _, _ := e.from("198.51.100.7", "GET", "/admin/features", adminTok); c != 200 {
		t.Fatalf("another address: %d", c)
	}
	// The block is in the audit log, once.
	_, audit, _ := e.from("198.51.100.7", "GET", "/admin/audit?action=admin.block", adminTok)
	if strings.Count(audit, `"admin.block"`) != 1 {
		t.Fatalf("the start of the block is audited once: %s", audit)
	}
	_, audit, _ = e.from("198.51.100.7", "GET", "/admin/audit?action=admin.blocked", adminTok)
	if strings.Count(audit, `"admin.blocked"`) != 1 {
		t.Fatalf("the first refusal is audited once: %s", audit)
	}
	_, sec, _ := e.from("198.51.100.7", "GET", "/admin/security", adminTok)
	if !strings.Contains(sec, `"blocked_addresses":["203.0.113.9"]`) {
		t.Fatalf("the security summary lists blocked addresses: %s", sec)
	}
	// The block ends.
	*clock = clock.Add(11 * time.Minute)
	if c, _, _ := e.from("203.0.113.9", "GET", "/admin/features", adminTok); c != 200 {
		t.Fatalf("after the block: %d", c)
	}
}

func TestFailuresOutsideTheWindowDoNotCount(t *testing.T) {
	e, clock := lockEnv(t, AdminLockout{Failures: 3, Window: time.Minute, Block: time.Minute, Delay: time.Millisecond})
	for i := 0; i < 5; i++ {
		e.from("203.0.113.9", "GET", "/admin/features", "wrong")
		*clock = clock.Add(40 * time.Second) // two failures never fit in one window
		if c, _, _ := e.from("203.0.113.9", "GET", "/admin/features", adminTok); c == 429 {
			t.Fatal("slow guessing must not block")
		}
	}
}

func TestLockoutCanBeTurnedOff(t *testing.T) {
	e, _ := lockEnv(t, AdminLockout{Failures: -1})
	for i := 0; i < 20; i++ {
		e.from("203.0.113.9", "GET", "/admin/features", "wrong")
	}
	if c, _, _ := e.from("203.0.113.9", "GET", "/admin/features", adminTok); c != 200 {
		t.Fatalf("no lockout: %d", c)
	}
}

// A flood of bad tokens cannot hold more than maxDelayed goroutines in the
// delay. The rest are answered at once.
func TestFailedSignInDelayHasACap(t *testing.T) {
	e, _ := lockEnv(t, AdminLockout{Failures: 1000000, Window: time.Minute, Block: time.Minute, Delay: 400 * time.Millisecond})
	const n = 300
	durations := make(chan time.Duration, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			r := httptest.NewRequest("GET", "/admin/features", nil)
			r.RemoteAddr = "203.0.113.9:5555"
			r.Header.Set("Authorization", "Bearer wrong")
			e.k.afterFailedSignIn(r)
			durations <- time.Since(start)
		}()
	}
	time.Sleep(150 * time.Millisecond) // the first ones are in the delay now
	if got := e.k.lock.delayed.Load(); got > maxDelayed || got == 0 {
		t.Fatalf("%d waiting in the delay; want 1 to %d", got, maxDelayed)
	}
	wg.Wait()
	close(durations)
	waited := 0
	for d := range durations {
		if d >= 300*time.Millisecond {
			waited++
		}
	}
	if waited > maxDelayed {
		t.Fatalf("%d failed sign-ins waited; at most %d may", waited, maxDelayed)
	}
	if got := e.k.lock.delayed.Load(); got != 0 {
		t.Fatalf("the slots are given back: %d", got)
	}
}
