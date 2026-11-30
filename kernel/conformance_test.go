// kernel/conformance_test.go

package kernel_test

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
			kernel.WithAdminToken(conformance.AdminToken),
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
