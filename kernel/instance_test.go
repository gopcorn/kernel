// kernel/instance_test.go

package kernel

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestInstanceIDShowsInInfoAndMetrics(t *testing.T) {
	k := New(WithLogger(quiet), WithInstanceID("pod-7"), WithBuildInfo("1.5.0", "abc"),
		WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	_, body := do(t, "GET", srv.URL+"/admin/info", "s3cret", "")
	if !strings.Contains(body, `"instance_id":"pod-7"`) || !strings.Contains(body, `"hostname"`) {
		t.Errorf("info = %s", body)
	}
	_, prom := do(t, "GET", srv.URL+"/metrics", "s3cret", "")
	if !strings.Contains(prom, `instance="pod-7"`) {
		t.Errorf("kernel_build_info has no instance label")
	}
}

func TestInstanceIDDefaultsToTheHostName(t *testing.T) {
	k := New(WithLogger(quiet))
	host, _ := os.Hostname()
	if ValidInstanceID(host) && k.instanceID != host {
		t.Errorf("instance id = %q, want the host name %q", k.instanceID, host)
	}
	if !ValidInstanceID(k.instanceID) {
		t.Errorf("instance id %q is not valid", k.instanceID)
	}
}

func TestAnInvalidInstanceIDIsReplaced(t *testing.T) {
	k := New(WithLogger(quiet), WithInstanceID("bad id with spaces"))
	if !ValidInstanceID(k.instanceID) || strings.Contains(k.instanceID, " ") {
		t.Errorf("instance id = %q", k.instanceID)
	}
	for id, want := range map[string]bool{"a": true, "pod-1.eu:2": true, "": false, "-x": false, strings.Repeat("a", 65): false, "a b": false} {
		if ValidInstanceID(id) != want {
			t.Errorf("ValidInstanceID(%q) = %v", id, !want)
		}
	}
}

// A release tag passed as the version is shown without its "kernel/" prefix.
func TestBuildInfoDropsTheTagPrefix(t *testing.T) {
	k := New(WithLogger(quiet), WithBuildInfo("kernel/v1.9.2", "abc"))
	if k.build.version != "v1.9.2" {
		t.Fatalf("version = %q, want v1.9.2", k.build.version)
	}
}
