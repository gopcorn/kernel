// conformance/cases.go

package conformance

import (
	"strings"
	"testing"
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
