// kernel/callgraph_test.go

package kernel

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestCallGraphCountsFeatureCalls(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	k.add("orders", sdk.Op{Name: "place", Access: sdk.Public, Handle: ok})
	k.add("wallet", sdk.Op{Name: "debit", Access: sdk.Internal, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Fail(402, "no_funds", "x") }}, sdk.Op{Name: "ping", Access: sdk.Internal, Handle: ok})
	from := sdk.Caller{Kind: sdk.FromFeature, Feature: "orders"}
	call := func(f, op string, c sdk.Caller) {
		k.Dispatch(context.Background(), sdk.Request{Feature: f, Op: op, Caller: c})
	}
	call("wallet", "ping", from)
	call("wallet", "ping", from)
	call("wallet", "debit", from)
	call("wallet", "nope", from)                                            // no such operation: not counted
	call("orders", "place", sdk.Caller{})                                   // from outside: not counted
	call("wallet", "ping", sdk.Caller{Kind: sdk.FromFeature, Feature: "x"}) // an unknown caller: not counted

	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	_, body := do(t, "GET", srv.URL+"/admin/calls", "s3cret", "")
	var got struct {
		Edges []callEdgeJSON `json:"edges"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Edges) != 2 {
		t.Fatalf("edges = %+v, want 2", got.Edges)
	}
	byOp := map[string]callEdgeJSON{}
	for _, e := range got.Edges {
		byOp[e.Op] = e
	}
	if e := byOp["ping"]; e.From != "orders" || e.Feature != "wallet" || e.Calls != 2 || e.ClientErrors != 0 {
		t.Errorf("ping edge = %+v", e)
	}
	if e := byOp["debit"]; e.Calls != 1 || e.ClientErrors != 1 {
		t.Errorf("debit edge = %+v", e)
	}
	_, prom := do(t, "GET", srv.URL+"/metrics", "s3cret", "")
	for _, want := range []string{
		`kernel_feature_calls_total{from="orders",feature="wallet",op="ping",class="2xx"} 2`,
		`kernel_feature_calls_total{from="orders",feature="wallet",op="debit",class="4xx"} 1`,
	} {
		if !strings.Contains(prom, want) {
			t.Errorf("metrics miss %s", want)
		}
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/calls", "", ""); res.StatusCode != 401 {
		t.Errorf("no token: %d", res.StatusCode)
	}
}

func TestCallGraphIsBounded(t *testing.T) {
	k := New(WithLogger(quiet))
	k.add("a", sdk.Op{Name: "x", Access: sdk.Public, Handle: ok})
	k.add("b", sdk.Op{Name: "y", Access: sdk.Internal, Handle: ok})
	k.calls.edges = map[callEdge]*edgeStat{}
	for i := 0; i < maxCallEdges; i++ {
		k.calls.edges[callEdge{"filler", "filler", strconv.Itoa(i)}] = &edgeStat{}
	}
	k.Dispatch(context.Background(), sdk.Request{Feature: "b", Op: "y", Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: "a"}})
	if n := len(k.calls.edges); n != maxCallEdges {
		t.Errorf("edges = %d, want the limit %d", n, maxCallEdges)
	}
	if _, ok := k.calls.edges[callEdge{"a", "b", "y"}]; ok {
		t.Error("a new edge was added past the limit")
	}
}
