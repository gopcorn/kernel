// conformance/cases.go

package conformance

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance/testfeatures"
	"github.com/gopcorn/kernel/sdk"
)

func unknownFeature(t *testing.T, c *client) {
	s, b := c.op("nope", "x", "", nil)
	c.want(404, s, b)
}

func unknownOp(t *testing.T, c *client) {
	s, b := c.op("echo", "nope", "", nil)
	c.want(404, s, b)
}

func internalFromOutside(t *testing.T, c *client) {
	// Even an operator cannot call an internal operation.
	for _, who := range []string{"", "user", "operator"} {
		s, b := c.op("secret", "ping", who, nil)
		c.want(404, s, b)
	}
}

func internalThroughFeature(t *testing.T, c *client) {
	s, b := c.op("relay", "forward", "", nil)
	c.want(200, s, b)
	if !strings.Contains(b, "pong") {
		t.Fatalf("body = %s, want it to contain pong", b)
	}
}

func accessLevels(t *testing.T, c *client) {
	cases := []struct {
		op     string
		caller string
		want   int
	}{
		{"say", "", 200}, // Public: anyone
		{"say", "user", 200},
		{"whoami", "", 401}, // User: needs sign-in
		{"whoami", "user", 200},
		{"whoami", "operator", 200},
		{"reset", "", 401}, // Admin: operators only
		{"reset", "user", 403},
		{"reset", "operator", 204},
	}
	for _, tc := range cases {
		s, b := c.op("echo", tc.op, tc.caller, []byte(`{"text":"hi"}`))
		if s != tc.want {
			t.Errorf("echo.%s as %q = %d, want %d (%s)", tc.op, tc.caller, s, tc.want, b)
		}
	}
}

func requiredScopes(t *testing.T, c *client) {
	cases := []struct {
		caller string
		want   int
		code   string
	}{
		{"", 401, "unauthorized"},          // Access is checked first
		{"user", 403, "missing_scope"},     // signed in, without the scope
		{"operator", 403, "missing_scope"}, // being staff does not grant scopes
		{"support", 204, ""},               // holds echo:shout
	}
	for _, tc := range cases {
		s, b := c.op("echo", "shout", tc.caller, nil)
		if s != tc.want || !strings.Contains(b, tc.code) {
			t.Errorf("echo.shout as %q = %d %s, want %d %s", tc.caller, s, b, tc.want, tc.code)
		}
	}
	// Ops without Requires are unchanged for a caller who holds scopes.
	if s, b := c.op("echo", "whoami", "support", nil); s != 200 {
		t.Errorf("echo.whoami as support = %d %s, want 200", s, b)
	}
}

func scopesBetweenFeatures(t *testing.T, c *client) {
	s, b := c.op("relay", "shout", "", nil)
	c.want(204, s, b)
}

func catalogRequires(t *testing.T, c *client) {
	s, b := c.admin("GET", "/admin/catalog", nil)
	c.want(200, s, b)
	if !strings.Contains(b, `"requires":["echo:shout"]`) {
		t.Fatalf("catalog does not list echo.shout's scope: %s", b)
	}
}

func listedHeaders(t *testing.T, c *client) {
	s, b := c.opWith("hook", "headers", "user", map[string]string{
		"X-Visible": "yes", "X-Hidden": "no", "Authorization": "Bearer t", "Cookie": "s=1",
	})
	c.want(200, s, b)
	if b != `{"X-Visible":"yes"}` {
		t.Fatalf("headers that reached the op = %s, want only X-Visible", b)
	}
}

func guardRefuses(t *testing.T, c *client) {
	for token, want := range map[string]int{"": 401, "wrong": 401, testfeatures.HookToken: 204} {
		s, b := c.opWith("hook", "guarded", "", map[string]string{"X-Hook-Token": token})
		if s != want || (want == 401 && !strings.Contains(b, "guard_failed")) {
			t.Errorf("token %q: %d %s, want %d", token, s, b, want)
		}
	}
}

func guardGrantsNothing(t *testing.T, c *client) {
	// The right token does not make an anonymous caller a user.
	s, b := c.opWith("hook", "member", "", map[string]string{"X-Hook-Token": testfeatures.HookToken})
	if s != 401 || !strings.Contains(b, "unauthorized") {
		t.Fatalf("anonymous with token = %d %s, want 401 unauthorized", s, b)
	}
	// A signed-in caller reaches the handler unchanged.
	s, b = c.opWith("hook", "member", "user", map[string]string{"X-Hook-Token": testfeatures.HookToken})
	if s != 200 || !strings.Contains(b, `"subject":"u1"`) || !strings.Contains(b, `"kind":1`) {
		t.Fatalf("user with token = %d %s", s, b)
	}
}

func guardsBetweenFeatures(t *testing.T, c *client) {
	s, b := c.op("relay", "hook", "", nil)
	c.want(204, s, b)
}

func callerReachesHandler(t *testing.T, c *client) {
	s, b := c.op("echo", "whoami", "user", nil)
	c.want(200, s, b)
	if !strings.Contains(b, `"subject":"u1"`) {
		t.Fatalf("body = %s, want subject u1", b)
	}
}

func bodyTooLarge(t *testing.T, c *client) {
	s, b := c.op("echo", "say", "", []byte(`{"text":"`+strings.Repeat("a", MaxBody)+`"}`))
	c.want(413, s, b)
}

func slowHandler(t *testing.T, c *client) {
	s, b := c.op("slow", "wait", "", nil)
	c.want(504, s, b)
}

func panicHandler(t *testing.T, c *client) {
	s, b := c.op("panic", "boom", "", nil)
	c.want(500, s, b)
	if strings.Contains(b, "boom") {
		t.Fatalf("the panic message leaked to the caller: %s", b)
	}
	// The kernel must still answer.
	s, b = c.op("echo", "say", "", []byte(`{"text":"still here"}`))
	c.want(200, s, b)
}

func flagging(t *testing.T, c *client) {
	s, b := c.admin("PUT", "/admin/features/echo", []byte(`{"enabled":false}`))
	c.want(200, s, b)
	s, b = c.op("echo", "say", "", []byte(`{"text":"hi"}`))
	c.want(503, s, b)
	// Other features are not affected.
	s, b = c.op("counter", "bump", "", nil)
	c.want(200, s, b)

	s, b = c.admin("PUT", "/admin/features/echo", []byte(`{"enabled":true}`))
	c.want(200, s, b)
	s, b = c.op("echo", "say", "", []byte(`{"text":"hi"}`))
	c.want(200, s, b)
}

func adminToken(t *testing.T, c *client) {
	s, b := c.do("GET", "/admin/features", "", "", nil)
	c.want(401, s, b)
	s, b = c.do("GET", "/admin/features", "", "wrong", nil)
	c.want(401, s, b)
	s, b = c.admin("GET", "/admin/features", nil)
	c.want(200, s, b)
}

func stateful(t *testing.T, c *client) {
	for want := 1; want <= 3; want++ {
		s, b := c.op("counter", "bump", "", nil)
		c.want(200, s, b)
		if !strings.Contains(b, `"n":`+string(rune('0'+want))) {
			t.Fatalf("call %d: body = %s", want, b)
		}
	}
}

// callbackURL makes a signed URL for the Callback feature, valid for life.
func callbackURL(t *testing.T, secret, id string, life time.Duration) string {
	t.Helper()
	u, err := sdk.SignCallbackURL([]byte(secret), "", "/v1/callbacks/result", id, time.Now().Add(life))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func callbackWorksOnce(t *testing.T, c *client) {
	u := callbackURL(t, testfeatures.CallbackSecret, "pay-1", time.Hour)
	s, b := c.do("POST", u, "", "", nil)
	c.want(204, s, b)
	// The same URL again: refused, and the handler does not run.
	s, b = c.do("POST", u, "", "", nil)
	c.want(409, s, b)
	if !strings.Contains(b, "already_handled") {
		t.Fatalf("body = %s, want it to say already_handled", b)
	}
	// Another ID is another callback.
	s, b = c.do("POST", callbackURL(t, testfeatures.CallbackSecret, "pay-2", time.Hour), "", "", nil)
	c.want(204, s, b)
}

func callbackForged(t *testing.T, c *client) {
	good := callbackURL(t, testfeatures.CallbackSecret, "pay-1", time.Hour)
	for name, u := range map[string]string{
		"no signature":        "/v1/callbacks/result",
		"another secret":      callbackURL(t, "another-secret-0123456789", "pay-1", time.Hour),
		"a changed ID":        strings.Replace(good, "cb_id=pay-1", "cb_id=pay-2", 1),
		"a signature cut off": good[:len(good)-2],
	} {
		s, b := c.do("POST", u, "", "", nil)
		if s != 401 {
			t.Errorf("%s: status = %d, want 401 (body %s)", name, s, b)
		}
	}
	// Nothing above used up the real URL.
	s, b := c.do("POST", good, "", "", nil)
	c.want(204, s, b)
}

func callbackExpired(t *testing.T, c *client) {
	u := callbackURL(t, testfeatures.CallbackSecret, "pay-1", 1100*time.Millisecond)
	time.Sleep(2200 * time.Millisecond)
	s, b := c.do("POST", u, "", "", nil)
	c.want(401, s, b)
}

// state reads the ticker feature.
func tickerState(t *testing.T, c *client) (runs, ticks int64, live bool) {
	t.Helper()
	s, b := c.op("ticker", "state", "", nil)
	c.want(200, s, b)
	var out struct {
		Runs  int64 `json:"runs"`
		Ticks int64 `json:"ticks"`
		Live  bool  `json:"live"`
	}
	if err := json.Unmarshal([]byte(b), &out); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return out.Runs, out.Ticks, out.Live
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// runnerLifecycle: a feature that is a Runner is started by the kernel, is
// started again after Run fails, stops while its feature is switched off and
// starts again when it is switched on.
func runnerLifecycle(t *testing.T, c *client) {
	// The first run fails on purpose, so seeing two runs shows the restart.
	waitUntil(t, "a second run after the first one failed", func() bool { r, _, live := tickerState(t, c); return r >= 2 && live })
	_, before, _ := tickerState(t, c)
	waitUntil(t, "ticks to grow", func() bool { _, n, _ := tickerState(t, c); return n > before })

	// While the feature is off the kernel must cancel the runner. Its operations answer 503 meanwhile,
	// so the proof is indirect: Run returns nil on cancel and a nil return is not restarted, so a
	// further run after switching on shows that the first one was stopped and the switch started a new one.
	runs, _, _ := tickerState(t, c)
	s, b := c.admin("PUT", "/admin/features/ticker", []byte(`{"enabled":false}`))
	c.want(200, s, b)
	time.Sleep(time.Second) // the kernel looks at the switch every few hundred milliseconds
	s, b = c.admin("PUT", "/admin/features/ticker", []byte(`{"enabled":true}`))
	c.want(200, s, b)
	waitUntil(t, "a new run after the feature was switched off and on", func() bool { r, _, live := tickerState(t, c); return r > runs && live })
}
