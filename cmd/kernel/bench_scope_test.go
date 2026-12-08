// cmd/kernel/bench_scope_test.go

package main

import (
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

// BenchmarkServeOpJWTWithRequires is the same call as BenchmarkServeOpJWT,
// to an operation that requires a scope the token grants. The difference
// between the two is the cost of reading the scope claim and checking it.
func BenchmarkServeOpJWTWithRequires(b *testing.B) {
	benchServeOp(b, sdk.Op{Access: sdk.User, Requires: []string{"payments:refund"}},
		map[string]any{"scope": "orders:read payments:refund"})
}
