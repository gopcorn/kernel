// cmd/kernel/conformance_test.go

package main

import (
	"net/http"
	"testing"

	"github.com/gopcorn/kernel/conformance"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// TestConformance runs the shared suite against this kernel.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, features ...sdk.Feature) http.Handler {
		k := kernel.New(
			kernel.WithTimeout(conformance.Timeout),
			kernel.WithMaxBody(conformance.MaxBody),
			kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: conformance.AdminToken, Scopes: []string{"*"}}),
			kernel.WithAuthenticate(conformance.Authenticate),
		)
		for _, f := range features {
			if err := k.Use(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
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
