// kernel/failures_test.go

package kernel

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestFailuresKeepOnlyServerErrorsWithoutText(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	k.add("pay", sdk.Op{Name: "charge", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(502, "gateway_down", "card 4111-1111-1111-1111 failed")
	}}, sdk.Op{Name: "check", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(404, "not_found", "x")
	}})
	run := func(op string) {
		k.Dispatch(context.Background(), sdk.Request{Feature: "pay", Op: op, Caller: sdk.Caller{Subject: "u1", Tenant: "acme"}})
	}
	run("charge")
	run("check") // 404: not kept
	k.Dispatch(context.Background(), sdk.Request{Feature: "nope", Op: "x"})

	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	_, body := do(t, "GET", srv.URL+"/admin/failures", "s3cret", "")
	if strings.Contains(body, "4111") || strings.Contains(body, "card") {
		t.Fatalf("error text leaked: %s", body)
	}
	var got struct {
		Failures []failure `json:"failures"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Failures) != 1 {
		t.Fatalf("failures = %+v, want 1", got.Failures)
	}
	f := got.Failures[0]
	if f.Feature != "pay" || f.Op != "charge" || f.Status != 502 || f.Code != "gateway_down" || f.Caller != "user" || f.Tenant != "acme" {
		t.Errorf("failure = %+v", f)
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/failures?limit=0", "s3cret", ""); res.StatusCode != 400 {
		t.Errorf("limit=0: %d, want 400", res.StatusCode)
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/failures", "", ""); res.StatusCode != 401 {
		t.Errorf("no token: %d, want 401", res.StatusCode)
	}
}

func TestFailuresRingKeepsTheNewest(t *testing.T) {
	var f failures
	for i := 0; i < failureKeep+30; i++ {
		f.add(failure{Feature: "a", Op: "x", Status: 500 + i%2, DurationMs: float64(i)})
	}
	all := f.list("", "", failureKeep)
	if len(all) != failureKeep || all[0].DurationMs != float64(failureKeep+29) || all[len(all)-1].DurationMs != 30 {
		t.Errorf("kept %d, first %v, last %v", len(all), all[0].DurationMs, all[len(all)-1].DurationMs)
	}
	if got := f.list("b", "", 10); len(got) != 0 {
		t.Errorf("filter by feature: %d rows", len(got))
	}
	if got := f.list("a", "x", 3); len(got) != 3 {
		t.Errorf("limit: %d rows", len(got))
	}
}
