// conformance/policy.go

package conformance

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/conformance/testfeatures"
	"github.com/gopcorn/kernel/sdk"
)

// PolicyFactory builds a kernel like Factory does, that also loads the
// policy file at policyPath when it starts. It returns an error when the
// kernel refuses to start, such as for a policy that would loosen a rule.
type PolicyFactory func(t *testing.T, policyPath string, features ...sdk.Feature) (http.Handler, error)

// RunPolicy runs the policy cases. A kernel that supports policy files must
// pass them: a policy can make an operation stricter, can never make one
// looser, and can be reloaded through POST /admin/policy/reload.
func RunPolicy(t *testing.T, newKernel PolicyFactory) {
	t.Setenv(testfeatures.CallbackSecretEnv, testfeatures.CallbackSecret) // the Callback feature reads it when it loads
	start := func(t *testing.T, body string) (*client, string, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "policy.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		h, err := newKernel(t, path, all()...)
		if err != nil {
			return nil, path, err
		}
		return newClient(t, h), path, nil
	}

	t.Run("a policy tightens access and scopes", func(t *testing.T) {
		c, _, err := start(t, "operations:\n  echo.say: {access: user}\n  echo.whoami: {requires: [echo:shout]}\n")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			op, caller string
			want       int
		}{
			{"say", "", 401}, {"say", "user", 200}, // was Public
			{"whoami", "user", 403}, {"whoami", "support", 200}, // now needs echo:shout
		} {
			if s, b := c.op("echo", tc.op, tc.caller, []byte(`{"text":"hi"}`)); s != tc.want {
				t.Errorf("echo.%s as %q = %d %s, want %d", tc.op, tc.caller, s, b, tc.want)
			}
		}
	})

	t.Run("a policy never loosens", func(t *testing.T) {
		for name, body := range map[string]string{
			"lower an Admin op":      "operations:\n  echo.reset: {access: user}\n",
			"open an Internal op":    "operations:\n  secret.ping: {access: user}\n",
			"scopes on a Public op":  "operations:\n  echo.say: {requires: [a:b]}\n",
			"an operation not there": "operations:\n  echo.nope: {access: admin}\n",
		} {
			if _, _, err := start(t, body); err == nil {
				t.Errorf("%s: the kernel started", name)
			}
		}
	})

	t.Run("a policy does not apply between features", func(t *testing.T) {
		c, _, err := start(t, "operations:\n  echo.shout: {access: admin, requires: [extra:scope]}\n")
		if err != nil {
			t.Fatal(err)
		}
		s, b := c.op("relay", "shout", "", nil)
		c.want(204, s, b)
	})

	t.Run("reload replaces the policy, and a bad file is refused", func(t *testing.T) {
		c, path, err := start(t, "operations:\n  echo.say: {access: user}\n")
		if err != nil {
			t.Fatal(err)
		}
		write := func(body string) {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("operations:\n  echo.whoami: {access: admin}\n")
		if s, b := c.admin("POST", "/admin/policy/reload", nil); s != 200 {
			t.Fatalf("reload: %d %s", s, b)
		}
		if s, _ := c.op("echo", "say", "", []byte(`{"text":"hi"}`)); s != 200 {
			t.Errorf("echo.say after reload = %d, want 200: the old rule must be gone", s)
		}
		if s, _ := c.op("echo", "whoami", "user", nil); s != 403 {
			t.Errorf("echo.whoami after reload = %d, want 403", s)
		}
		write("operations:\n  echo.reset: {access: user}\n")
		if s, b := c.admin("POST", "/admin/policy/reload", nil); s != 400 || !strings.Contains(b, "error") {
			t.Fatalf("reload of a loosening policy = %d %s, want 400", s, b)
		}
		if s, _ := c.op("echo", "whoami", "user", nil); s != 403 {
			t.Errorf("after a refused reload the previous policy must stay: echo.whoami = %d", s)
		}
	})
}
