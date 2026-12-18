// cmd/kernel/conformance_test.go

package main

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

// TestConformance runs the shared suite against this kernel.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, features ...sdk.Feature) http.Handler {
		k := kernel.New(
			kernel.WithTimeout(conformance.Timeout),
			kernel.WithMaxBody(conformance.MaxBody),
			kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: conformance.AdminToken, Scopes: []string{"*"}}),
			kernel.WithAuthenticate(conformance.Authenticate),
			kernel.WithRunners(runner.Config{BackoffMin: 20 * time.Millisecond, BackoffMax: 100 * time.Millisecond}),
		)
		for _, f := range features {
			if err := k.Use(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { k.Drain(); _ = k.StopRunners(context.Background()) })
		return k.Handler()
	})
}

// TestPolicyConformance runs the policy cases against this kernel.
func TestPolicyConformance(t *testing.T) {
	conformance.RunPolicy(t, func(t *testing.T, policyPath string, features ...sdk.Feature) (http.Handler, error) {
		k := kernel.New(
			kernel.WithTimeout(conformance.Timeout),
			kernel.WithMaxBody(conformance.MaxBody),
			kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: conformance.AdminToken, Scopes: []string{"*"}}),
			kernel.WithAuthenticate(conformance.Authenticate),
			kernel.WithPolicyFile(policyPath),
		)
		for _, f := range features {
			if err := k.Use(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := k.Start(); err != nil {
			return nil, err
		}
		return k.Handler(), nil
	})
}

// TestWorkflowConformance runs the workflow cases against this kernel.
func TestWorkflowConformance(t *testing.T) {
	conformance.RunWorkflows(t, func(t *testing.T, engine sdk.WorkflowEngine, features ...sdk.Feature) http.Handler {
		k := kernel.New(
			kernel.WithTimeout(conformance.Timeout),
			kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: conformance.AdminToken, Scopes: []string{"*"}}),
			kernel.WithAuthenticate(conformance.Authenticate),
			kernel.WithWorkflows(engine),
		)
		for _, f := range features {
			if err := k.Use(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { k.Drain(); _ = k.StopRunners(context.Background()) })
		return k.Handler()
	})
}
