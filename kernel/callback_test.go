// kernel/callback_test.go

package kernel

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

const callbackSecret = "a-callback-secret-0123456789"

// callbackKernel loads feature "hook" with a callback operation "result": a
// signed URL guard, and a handler that counts its runs and answers with *status.
func callbackKernel(t *testing.T, status *atomic.Int32, runs *atomic.Int32, opts ...Option) *Kernel {
	t.Helper()
	k := hookKernel(t, map[string]string{"CB_SECRET": callbackSecret},
		sdk.Op{Name: "result", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.SignedURL("CB_SECRET")},
			Handle: func(context.Context, sdk.Request) sdk.Response {
				runs.Add(1)
				return sdk.Response{Status: int(status.Load())}
			}})
	for _, o := range opts {
		o(k)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	return k
}

func callbackURL(t *testing.T, id string, life time.Duration) string {
	t.Helper()
	u, err := sdk.SignCallbackURL([]byte(callbackSecret), "", "/v1/hook/result", id, time.Now().Add(life))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func callURL(k *Kernel, u string) (int, string) {
	r := httptest.NewRequest("POST", u, strings.NewReader("{}"))
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestSignedCallbackWorksOnceAndRepeatsDoNotRunTheHandler(t *testing.T) {
	var status, runs atomic.Int32
	status.Store(200)
	k := callbackKernel(t, &status, &runs)
	u := callbackURL(t, "pay-1", time.Hour)

	if c, b := callURL(k, u); c != 200 {
		t.Fatalf("the first call: %d %s", c, b)
	}
	c, b := callURL(k, u)
	if c != 409 || !strings.Contains(b, "already_handled") {
		t.Fatalf("a repeat must be 409 already_handled: %d %s", c, b)
	}
	if runs.Load() != 1 {
		t.Fatalf("the handler ran %d times; want 1", runs.Load())
	}
	// Another payment has its own URL.
	if c, _ := callURL(k, callbackURL(t, "pay-2", time.Hour)); c != 200 {
		t.Fatalf("another ID: %d", c)
	}
	if runs.Load() != 2 {
		t.Fatalf("runs %d; want 2", runs.Load())
	}
}

func TestSignedCallbackRefusesForgedTamperedAndExpiredURLs(t *testing.T) {
	var status, runs atomic.Int32
	status.Store(200)
	k := callbackKernel(t, &status, &runs)
	good := callbackURL(t, "pay-1", time.Hour)
	forged, _ := sdk.SignCallbackURL([]byte("a-different-secret-0123456789"), "", "/v1/hook/result", "pay-1", time.Now().Add(time.Hour))
	cases := map[string]string{
		"no signature at all":   "/v1/hook/result",
		"a forged signature":    forged,
		"a changed ID":          strings.Replace(good, "cb_id=pay-1", "cb_id=pay-2", 1),
		"a signature cut short": good[:len(good)-2],
	}
	for name, u := range cases {
		c, b := callURL(k, u)
		if c != 401 || !strings.Contains(b, "guard_failed") {
			t.Errorf("%s: %d %s; want 401 guard_failed", name, c, b)
		}
	}
	// A URL made for another operation does not work on this one.
	other, _ := sdk.SignCallbackURL([]byte(callbackSecret), "", "/v1/hook/refund", "pay-1", time.Now().Add(time.Hour))
	if c, _ := callURL(k, strings.Replace(other, "/refund", "/result", 1)); c != 401 {
		t.Errorf("a URL for another path: %d", c)
	}
	if runs.Load() != 0 {
		t.Fatalf("the handler must not run for a refused call: %d", runs.Load())
	}
	// Expiry: a URL that lives one second, used after it ended.
	short, err := sdk.SignCallbackURL([]byte(callbackSecret), "", "/v1/hook/result", "pay-3", time.Now().Add(1100*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2200 * time.Millisecond)
	if c, _ := callURL(k, short); c != 401 {
		t.Fatalf("an expired URL: %d", c)
	}
}

// A callback that fails is not used up: the sender's retry is handled.
func TestSignedCallbackIsFreeAgainWhenTheHandlerFails(t *testing.T) {
	var status, runs atomic.Int32
	status.Store(500)
	k := callbackKernel(t, &status, &runs)
	u := callbackURL(t, "pay-1", time.Hour)
	if c, _ := callURL(k, u); c != 500 {
		t.Fatalf("the failing call: %d", c)
	}
	status.Store(200)
	if c, _ := callURL(k, u); c != 200 {
		t.Fatalf("the retry after a failure must be handled: %d", c)
	}
	if c, _ := callURL(k, u); c != 409 {
		t.Fatalf("after success the URL is used up: %d", c)
	}
	if runs.Load() != 2 {
		t.Fatalf("handler runs %d; want 2 (failure, then success)", runs.Load())
	}
}

// Two copies of one callback that arrive together run the handler once.
func TestSignedCallbackDuplicatesInParallelRunOnce(t *testing.T) {
	var status, runs atomic.Int32
	status.Store(200)
	gate := make(chan struct{})
	k := hookKernel(t, map[string]string{"CB_SECRET": callbackSecret},
		sdk.Op{Name: "result", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.SignedURL("CB_SECRET")},
			Handle: func(context.Context, sdk.Request) sdk.Response {
				runs.Add(1)
				<-gate // hold the first request so the others arrive during it
				return sdk.Response{Status: 200}
			}})
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	u := callbackURL(t, "pay-1", time.Hour)
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c, _ := callURL(k, u); codes <- c }()
	}
	time.Sleep(300 * time.Millisecond) // the others have been answered 409 while the first holds
	close(gate)
	wg.Wait()
	close(codes)
	var ok, conflict int
	for c := range codes {
		switch c {
		case 200:
			ok++
		case 409:
			conflict++
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if ok != 1 || conflict != 7 || runs.Load() != 1 {
		t.Fatalf("200s: %d, 409s: %d, handler runs: %d; want 1, 7, 1", ok, conflict, runs.Load())
	}
}

// A broken replay store must not let a callback through unchecked.
type brokenReplay struct{}

func (brokenReplay) Begin(context.Context, string, time.Duration, time.Time) (int, error) {
	return 0, context.DeadlineExceeded
}
func (brokenReplay) Finish(context.Context, string, time.Time, bool) error { return nil }

func TestSignedCallbackFailsClosedWhenTheReplayStoreFails(t *testing.T) {
	var status, runs atomic.Int32
	status.Store(200)
	k := callbackKernel(t, &status, &runs, WithReplayStore(brokenReplay{}))
	c, b := callURL(k, callbackURL(t, "pay-1", time.Hour))
	if c != 503 || !strings.Contains(b, "callback_unavailable") || runs.Load() != 0 {
		t.Fatalf("%d %s, runs %d; want 503 callback_unavailable and no run", c, b, runs.Load())
	}
}

func TestCallbackWithoutAGuardStopsStartup(t *testing.T) {
	k := New(WithLogger(quiet))
	err := k.Use(fakeFeature{"hook", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "result", Access: sdk.Public, Callback: true,
			Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{} }})
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "authenticates the sender") {
		t.Fatalf("err = %v", err)
	}
}

// Guards that read the URL get the path and the query; a call between features gets no guards.
func TestGuardSeesPathAndQuery(t *testing.T) {
	var gotPath, gotQuery string
	spy := sdk.Custom(nil, func(_ context.Context, r sdk.GuardRequest) error {
		gotPath, gotQuery = r.Path, r.Query
		return nil
	})
	k := hookKernel(t, nil, sdk.Op{Name: "spy", Access: sdk.Public, Guards: []sdk.Guard{spy},
		Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if c, _ := callURL(k, "/v1/hook/spy?a=1&b=two"); c != 204 {
		t.Fatalf("status %d", c)
	}
	if gotPath != "/v1/hook/spy" || gotQuery != "a=1&b=two" {
		t.Fatalf("the guard saw %q and %q", gotPath, gotQuery)
	}
}
