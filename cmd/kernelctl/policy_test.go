// cmd/kernelctl/policy_test.go

package main

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPolicyShow(t *testing.T) {
	_, got := fakeKernel(t, func(*http.Request) (int, string) {
		return 200, `{"file":"/etc/kernel/policy.yaml","loaded_at":"2026-12-08T10:00:00Z","sha256":"abc123def456",
		"operations":{"wallet.credit":{"access":"admin","requires":["wallet:credit"]},"orders.cancel":{"requires":["orders:cancel"]}}}`
	})
	var out bytes.Buffer
	if err := run([]string{"policy", "show"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/etc/kernel/policy.yaml", "abc123def456", "OPERATION", "wallet.credit", "admin", "wallet:credit", "orders.cancel"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if (*got)[0].method != "GET" || (*got)[0].path != "/admin/policy" {
		t.Fatalf("%+v", (*got)[0])
	}
}

func TestPolicyShowWithoutFile(t *testing.T) {
	fakeKernel(t, func(*http.Request) (int, string) { return 200, `{"file":"","operations":{}}` })
	var out bytes.Buffer
	if err := run([]string{"policy", "show"}, &out); err != nil || !strings.Contains(out.String(), "no policy file") {
		t.Fatalf("%v %s", err, out.String())
	}
}

func TestPolicyReload(t *testing.T) {
	_, got := fakeKernel(t, func(*http.Request) (int, string) {
		return 200, `{"sha256":"0123456789ab","operations":["orders.cancel","wallet.credit"]}`
	})
	var out bytes.Buffer
	if err := run([]string{"policy", "reload"}, &out); err != nil || !strings.Contains(out.String(), "2 operation(s) orders.cancel, wallet.credit") {
		t.Fatalf("%v %s", err, out.String())
	}
	if (*got)[0].method != "POST" || (*got)[0].path != "/admin/policy/reload" {
		t.Fatalf("%+v", (*got)[0])
	}
}

func TestPolicyErrors(t *testing.T) {
	fakeKernel(t, func(*http.Request) (int, string) {
		return 400, `{"error":"policy /p.yaml: pay.nope: no such operation; the previous policy is still in force"}`
	})
	if err := run([]string{"policy", "reload"}, io.Discard); err == nil || !strings.Contains(err.Error(), "still in force") {
		t.Fatalf("err = %v", err)
	}
	fakeKernel(t, func(*http.Request) (int, string) {
		return 404, `{"error":"no policy file is configured (KERNEL_POLICY_FILE)"}`
	})
	if err := run([]string{"policy", "reload"}, io.Discard); err == nil || !strings.Contains(err.Error(), "KERNEL_POLICY_FILE") {
		t.Fatalf("err = %v", err)
	}
	for _, args := range [][]string{{"policy"}, {"policy", "edit"}, {"policy", "show", "x"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v should fail", args)
		}
	}
}
