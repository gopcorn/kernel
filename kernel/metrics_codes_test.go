// kernel/metrics_codes_test.go

package kernel

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

func TestErrorCodesAreCountedAndBounded(t *testing.T) {
	k := New(WithLogger(quiet))
	bump(k, "orders", "place", 409, 3, time.Millisecond, "insufficient_funds")
	bump(k, "orders", "place", 404, 1, time.Millisecond, "") // no code: from the status
	bump(k, "orders", "place", 200, 5, time.Millisecond, "")
	for i := 0; i < maxErrorCodes+5; i++ {
		bump(k, "orders", "place", 422, 1, time.Millisecond, fmt.Sprintf("bad_%d", i))
	}
	s := k.metrics.snapshot()["orders.place"]
	if s.ByCode["409 insufficient_funds"] != 3 || s.ByCode["404 not_found"] != 1 {
		t.Fatalf("by code: %v", s.ByCode)
	}
	if _, has := s.ByCode["200 "]; has || len(s.ByCode) > maxErrorCodes+1 {
		t.Fatalf("a success has no code, and the codes stop growing: %d entries", len(s.ByCode))
	}
	if s.ByCode["422 other"] == 0 {
		t.Fatalf("codes past the limit are counted as other: %v", s.ByCode)
	}
}

func TestErrorCodeFromTheBody(t *testing.T) {
	for body, want := range map[string]string{
		string(sdk.Fail(409, "insufficient_funds", "x").Body):  "insufficient_funds",
		`{"error":{"code":"a\"b"}}`:                            "invalid_code",
		`{"error":{"code":"has space"}}`:                       "invalid_code",
		`not json`:                                             "",
		`{"error":"plain"}`:                                    "",
		`{"error":{"code":"` + strings.Repeat("x", 80) + `"}}`: "",
	} {
		if got := errorCode([]byte(body)); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}

func TestPrometheusHasErrorCodesAndAdminMetricsHasQuantiles(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "a", Token: "tok-0123456789abcdef", Scopes: []string{"*"}}))
	failing := func(_ context.Context, _ sdk.Request) sdk.Response { return sdk.Fail(409, "insufficient_funds", "no") }
	k.add("wallet", sdk.Op{Name: "debit", Access: sdk.Public, Handle: failing})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	for i := 0; i < 4; i++ {
		do(t, "POST", srv.URL+"/v1/wallet/debit", "", "{}")
	}
	_, prom := do(t, "GET", srv.URL+"/metrics", "tok-0123456789abcdef", "")
	if !strings.Contains(prom, `kernel_request_errors_total{feature="wallet",op="debit",status="409",code="insufficient_funds"} 4`) {
		t.Fatalf("no error code line:\n%s", prom)
	}
	if !strings.Contains(prom, `kernel_requests_total{feature="wallet",op="debit",status="409"} 4`) {
		t.Fatal("kernel_requests_total must keep its labels")
	}
	_, js := do(t, "GET", srv.URL+"/admin/metrics", "tok-0123456789abcdef", "")
	for _, want := range []string{`"by_code":{"409 insufficient_funds":4}`, `"p50_seconds"`, `"p95_seconds"`, `"p99_seconds"`} {
		if !strings.Contains(js, want) {
			t.Errorf("/admin/metrics lacks %s:\n%s", want, js)
		}
	}
}
