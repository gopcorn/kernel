// conformance/workflows.go

package conformance

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance/testfeatures"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/sdktest"
)

// WorkflowFactory builds a kernel like Factory does, with the workflow engine
// given to it (kernel.WithWorkflows). The engine is what NewWorkflowEngine returns.
type WorkflowFactory func(t *testing.T, engine sdk.WorkflowEngine, features ...sdk.Feature) http.Handler

// NewWorkflowEngine returns the in-memory engine that RunWorkflows asks the
// kernel to use. It follows the sdk.WorkflowEngine contract with no server.
func NewWorkflowEngine() sdk.WorkflowEngine { return sdktest.NewEngine() }

// RunWorkflows runs the workflow cases. A kernel that supports workflows must
// pass them: a feature starts a workflow from an operation, a repeated start does
// nothing, the steps run as operation calls, a signal wakes the workflow, and the
// admin API shows and controls it with its own scopes.
func RunWorkflows(t *testing.T, newKernel WorkflowFactory) {
	start := func(t *testing.T) *client {
		t.Helper()
		return newClient(t, newKernel(t, NewWorkflowEngine(), testfeatures.Echo(), testfeatures.Flow()))
	}
	waitFor := func(t *testing.T, c *client, id, status string) string {
		t.Helper()
		var body string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			s, b := c.admin("GET", "/admin/workflows/"+id, nil)
			body = b
			if s == 200 && strings.Contains(b, `"status":"`+status+`"`) {
				return b
			}
		}
		t.Fatalf("workflow %s never reached %s: %s", id, status, body)
		return ""
	}

	t.Run("a workflow starts once, runs its steps and waits for a signal", func(t *testing.T) {
		c := start(t)
		s, b := c.op("flow", "start", "", []byte("w1"))
		c.want(200, s, b)
		if b != "started" {
			t.Fatalf("first start = %q", b)
		}
		s, b = c.op("flow", "start", "", []byte("w1"))
		c.want(200, s, b)
		if b != "exists" {
			t.Fatalf("a repeated start must do nothing, got %q", b)
		}
		waitFor(t, c, "w1", "running")
		s, b = c.op("flow", "signal", "", []byte("w1"))
		c.want(200, s, b)
		got := waitFor(t, c, "w1", "completed")
		if !strings.Contains(got, "hello w1") {
			t.Fatalf("the result must be what the step (echo.say) returned: %s", got)
		}
	})

	t.Run("a signal for an unknown workflow is 404", func(t *testing.T) {
		c := start(t)
		s, b := c.op("flow", "signal", "", []byte("nope"))
		c.want(404, s, b)
	})

	t.Run("the admin API needs a token with the right scope", func(t *testing.T) {
		c := start(t)
		s, b := c.do("GET", "/admin/workflows", "", "", nil)
		c.want(401, s, b)
		s, b = c.do("GET", "/admin/workflows", "", "wrong", nil)
		c.want(401, s, b)
		s, b = c.admin("GET", "/admin/workflows", nil)
		c.want(200, s, b)
		s, b = c.admin("GET", "/admin/workflows/unknown", nil)
		c.want(404, s, b)
		s, b = c.admin("POST", "/admin/workflows/unknown/signal/go", nil)
		c.want(404, s, b)
	})

	t.Run("an operator can signal and terminate", func(t *testing.T) {
		c := start(t)
		s, b := c.op("flow", "start", "", []byte("w2"))
		c.want(200, s, b)
		waitFor(t, c, "w2", "running")
		s, b = c.admin("POST", "/admin/workflows/w2/signal/go", nil)
		c.want(200, s, b)
		waitFor(t, c, "w2", "completed")

		s, b = c.op("flow", "start", "", []byte("w3"))
		c.want(200, s, b)
		waitFor(t, c, "w3", "running")
		s, b = c.admin("POST", "/admin/workflows/w3/terminate", []byte(`{"reason":"test"}`))
		c.want(200, s, b)
		waitFor(t, c, "w3", "terminated")
	})
}
