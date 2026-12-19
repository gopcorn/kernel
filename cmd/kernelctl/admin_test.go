// cmd/kernelctl/admin_test.go

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type seen struct{ method, path, auth, body string }

func fakeKernel(t *testing.T, reply func(r *http.Request) (int, string)) (*httptest.Server, *[]seen) {
	t.Helper()
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Method, r.URL.EscapedPath(), r.Header.Get("Authorization"), string(b)})
		code, body := reply(r)
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KERNEL_URL", srv.URL)
	t.Setenv("KERNEL_ADMIN_TOKEN", "tok")
	return srv, &got
}

func TestFeaturesListPrintsATable(t *testing.T) {
	_, got := fakeKernel(t, func(*http.Request) (int, string) {
		return 200, `[{"name":"echo","enabled":true,"ops":2,"version":"1.2.0"},
		{"name":"pay","enabled":true,"ops":1,"percent":25,"tenants":{"acme":false,"zed":true}},
		{"name":"old","enabled":false,"ops":1},
		{"name":"flaky","enabled":true,"ops":1,"circuit":"open"}]`
	})
	var out bytes.Buffer
	if err := run([]string{"features"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"echo", "1.2.0", "25% rollout", "acme=off,zed=on", "old", "circuit open"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if (*got)[0].auth != "Bearer tok" || (*got)[0].path != "/admin/features" {
		t.Fatalf("%+v", (*got)[0])
	}
}

func TestOpsPrintsAccessAndRequires(t *testing.T) {
	_, got := fakeKernel(t, func(*http.Request) (int, string) {
		return 200, `[{"name":"orders","ops":[{"name":"place","access":"user"}]},
		{"name":"pay","ops":[{"name":"balance","access":"user"},{"name":"refund","access":"user","requires":["audit:write","payments:refund"]},{"name":"hook","access":"public","guards":["allow_ips","static_key"]},{"name":"close","access":"user","policy_access":"admin","policy_requires":["audit:write"]}]}]`
	})
	var out bytes.Buffer
	if err := run([]string{"ops"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"REQUIRES", "GUARDS", "orders", "place", "refund", "audit:write,payments:refund", "allow_ips,static_key", "POLICY", "access admin +audit:write"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if (*got)[0].path != "/admin/catalog" {
		t.Fatalf("asked for %s", (*got)[0].path)
	}

	out.Reset()
	if err := run([]string{"ops", "pay"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "orders") || !strings.Contains(out.String(), "balance") {
		t.Fatalf("ops pay should list only pay:\n%s", out.String())
	}
	if err := run([]string{"ops", "nope"}, io.Discard); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown feature: err = %v", err)
	}
	if err := run([]string{"ops", "a", "b"}, io.Discard); err == nil {
		t.Fatal("two arguments should fail")
	}
}

func TestFeatureCommandsSendTheRightRequests(t *testing.T) {
	_, got := fakeKernel(t, func(*http.Request) (int, string) { return 200, `{"name":"pay","enabled":true,"ops":1}` })
	for _, args := range [][]string{
		{"features", "off", "pay"},
		{"features", "on", "pay"},
		{"features", "percent", "pay", "10"},
		{"features", "tenant", "pay", "acme", "off"},
		{"features", "tenant", "pay", "acme", "clear"},
		{"op", "off", "pay.refund"},
	} {
		if err := run(args, io.Discard); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	want := []struct{ path, body string }{
		{"/admin/features/pay", `{"enabled":false}`},
		{"/admin/features/pay", `{"enabled":true}`},
		{"/admin/features/pay", `{"percent":10}`},
		{"/admin/features/pay/tenants/acme", `{"enabled":false}`},
		{"/admin/features/pay/tenants/acme", `{"enabled":null}`},
		{"/admin/operations/pay/refund", `{"enabled":false}`},
	}
	for i, w := range want {
		g := (*got)[i]
		var a, b any
		json.Unmarshal([]byte(g.body), &a)
		json.Unmarshal([]byte(w.body), &b)
		if g.method != "PUT" || g.path != w.path || !equalJSON(a, b) {
			t.Errorf("request %d: %+v, want PUT %s %s", i, g, w.path, w.body)
		}
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestAdminErrorsAreReadable(t *testing.T) {
	for code, want := range map[int]string{401: "did not accept the admin token", 403: "scope", 501: "cannot keep tenant", 404: "unknown feature"} {
		code := code
		fakeKernel(t, func(*http.Request) (int, string) { return code, `{"error":"unknown feature"}` })
		err := run([]string{"features", "on", "x"}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("status %d: %v, want it to mention %q", code, err, want)
		}
	}
}

func TestAdminNeedsAToken(t *testing.T) {
	t.Setenv("KERNEL_ADMIN_TOKEN", "")
	if err := run([]string{"features"}, io.Discard); err == nil || !strings.Contains(err.Error(), "KERNEL_ADMIN_TOKEN") {
		t.Fatalf("%v", err)
	}
}

func TestBadArguments(t *testing.T) {
	t.Setenv("KERNEL_ADMIN_TOKEN", "tok")
	for _, args := range [][]string{
		{}, {"nope"}, {"features", "percent", "x", "101"}, {"features", "percent", "x", "abc"},
		{"features", "tenant", "x", "t", "maybe"}, {"features", "on"}, {"new"}, {"new", "thing"},
	} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v should fail", args)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"version"}, &out); err != nil || strings.TrimSpace(out.String()) != version {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestRunnersListPrintsATable(t *testing.T) {
	_, got := fakeKernel(t, func(*http.Request) (int, string) {
		return 200, `[{"feature":"orders","name":"orders","state":"running","ready":true,"restarts":2,"last_error":"broker down"},
		{"feature":"sweep","name":"sweep","state":"stopped","switched_off":true}]`
	})
	var out bytes.Buffer
	if err := run([]string{"runners", "list"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"orders", "running", "true", "broker down", "stopped (feature off)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if (*got)[0].path != "/admin/runners" {
		t.Fatalf("%+v", (*got)[0])
	}
}

func TestWorkflowsCommands(t *testing.T) {
	_, got := fakeKernel(t, func(r *http.Request) (int, string) {
		switch {
		case r.URL.Path == "/admin/workflows":
			return 200, `[{"id":"o1","name":"pay.collect","status":"running","start":"2026-01-01T00:00:00Z"}]`
		case strings.HasSuffix(r.URL.Path, "/o1") && r.Method == "GET":
			return 200, `{"id":"o1","name":"pay.collect","status":"failed","error":"boom","start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:01:00Z"}`
		}
		return 200, `{"status":"ok"}`
	})
	var out bytes.Buffer
	for _, args := range [][]string{{"workflows"}, {"workflows", "show", "o1"}, {"workflows", "signal", "o1", "confirmed", `{"a":1}`}, {"workflows", "terminate", "o1", "stuck"}} {
		if err := run(args, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, want := range []string{"pay.collect", "running", "error:   boom", "sent confirmed to o1", "terminated o1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	paths := ""
	for _, r := range *got {
		paths += r.path + " "
	}
	for _, want := range []string{"/admin/workflows ", "/admin/workflows/o1 ", "/admin/workflows/o1/signal/confirmed ", "/admin/workflows/o1/terminate "} {
		if !strings.Contains(paths, want) {
			t.Errorf("no request to %s: %s", want, paths)
		}
	}
	if err := run([]string{"workflows", "signal", "o1", "x", "not json"}, &out); err == nil {
		t.Fatal("a signal body that is not JSON must be refused")
	}
}

func TestOpCommandChecksItsArguments(t *testing.T) {
	fakeKernel(t, func(*http.Request) (int, string) { return 200, `{"enabled":false}` })
	for _, args := range [][]string{{"op"}, {"op", "off"}, {"op", "maybe", "pay.refund"}, {"op", "off", "refund"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
	var buf bytes.Buffer
	if err := run([]string{"op", "off", "pay.refund"}, &buf); err != nil || !strings.Contains(buf.String(), "pay.refund: off") {
		t.Errorf("output %q, err %v", buf.String(), err)
	}
}
