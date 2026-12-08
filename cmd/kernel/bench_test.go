// cmd/kernel/bench_test.go

package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/kernel/auth"
	"github.com/gopcorn/kernel/sdk"
)

// benchFeature has one User operation that does nothing, so the benchmarks
// measure the kernel's path (sign-in, checks, dispatch), not a handler.
type benchFeature struct{ op sdk.Op }

func (benchFeature) Name() string            { return "bench" }
func (f benchFeature) Init(h sdk.Host) error { h.Handle(f.op); return nil }

// benchServeOp sends POST /v1/bench/op through the kernel's HTTP handler,
// signed in with an HS256 JWT checked by the stock authenticator.
func benchServeOp(b *testing.B, op sdk.Op, claims map[string]any) {
	b.Helper()
	secret := []byte("bench-secret-bench-secret-bench-secret")
	chain, err := auth.New(authConfig{JWTSecret: secret}.config()) // the real clock, as the binary uses
	if err != nil {
		b.Fatal(err)
	}
	op.Name, op.Handle = "op", func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }
	k := kernel.New(
		kernel.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		kernel.WithAuthenticate(chain.Authenticate),
	)
	if err := k.Use(benchFeature{op}); err != nil {
		b.Fatal(err)
	}
	claims["sub"], claims["exp"] = "u1", time.Now().Add(time.Hour).Unix()
	token := "Bearer " + sign(secret, map[string]string{"alg": "HS256", "typ": "JWT"}, claims)
	h := k.Handler()
	b.ReportAllocs()
	for b.Loop() {
		r := httptest.NewRequest("POST", "/v1/bench/op", strings.NewReader(`{}`))
		r.Header.Set("Authorization", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNoContent {
			b.Fatalf("status %d: %s", w.Code, w.Body)
		}
	}
}

// BenchmarkServeOpJWT is the Phase 0 baseline: one signed-in call to a User
// operation with no scope requirement. It compiles against the kernel from
// before scopes existed (with authenticator() in place of the chain), which
// is how the Phase 0 baseline was taken.
func BenchmarkServeOpJWT(b *testing.B) {
	benchServeOp(b, sdk.Op{Access: sdk.User}, map[string]any{})
}
