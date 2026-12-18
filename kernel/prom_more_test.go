package kernel

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

type textSource string

func (s textSource) WritePrometheus(w io.Writer) { io.WriteString(w, string(s)) }

func scrape(t *testing.T, k *Kernel, path string) string {
	t.Helper()
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	res, body := do(t, "GET", srv.URL+path, "s3cret", "")
	if res.StatusCode != 200 {
		t.Fatalf("%s: %d %s", path, res.StatusCode, body)
	}
	return body
}

func metricsKernel(opts ...Option) *Kernel {
	opts = append([]Option{WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}})}, opts...)
	k := New(opts...)
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	return k
}

func TestMetricsFeatureEnabledAndBuildInfo(t *testing.T) {
	k := metricsKernel(WithBuildInfo("v1.2.3", "abc123"))
	body := scrape(t, k, "/metrics")
	for _, want := range []string{`kernel_feature_enabled{feature="echo"} 1`, `kernel_build_info{version="v1.2.3",config_hash="abc123"`, "kernel_feature_processes 0"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestMetricsCustomBucketsAndPath(t *testing.T) {
	k := metricsKernel(WithLatencyBuckets(0.5, 1), WithMetricsPath("/-/metrics"))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	do(t, "POST", srv.URL+"/v1/echo/say", "", `{}`)
	_, body := do(t, "GET", srv.URL+"/-/metrics", "s3cret", "")
	if !strings.Contains(body, `le="0.5"`) || !strings.Contains(body, `le="1"`) || strings.Contains(body, `le="0.001"`) {
		t.Fatalf("buckets:\n%s", body)
	}
	if res, _ := do(t, "GET", srv.URL+"/metrics", "s3cret", ""); res.StatusCode == 200 {
		t.Fatal("the default path must be gone")
	}
}

func TestMetricsOff(t *testing.T) {
	k := metricsKernel(WithoutMetrics())
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	if res, _ := do(t, "GET", srv.URL+"/metrics", "s3cret", ""); res.StatusCode != 404 {
		t.Fatalf("got %d", res.StatusCode)
	}
}

func TestMetricsSourceDuplicateNamesAreSkipped(t *testing.T) {
	src1 := textSource("# HELP my_pool Pool size.\n# TYPE my_pool gauge\nmy_pool 3\n")
	dup := textSource("# HELP kernel_in_flight again.\n# TYPE kernel_in_flight gauge\nkernel_in_flight 99\n" +
		"# HELP my_pool Pool size, again.\n# TYPE my_pool gauge\nmy_pool 7\n# HELP other Other.\n# TYPE other counter\nother 1\n")
	k := metricsKernel(WithMetrics(src1, dup))
	body := scrape(t, k, "/metrics")
	if strings.Count(body, "# TYPE kernel_in_flight") != 1 || strings.Contains(body, "kernel_in_flight 99") {
		t.Fatalf("kernel metric repeated:\n%s", body)
	}
	if strings.Count(body, "# TYPE my_pool") != 1 || strings.Contains(body, "my_pool 7") || !strings.Contains(body, "my_pool 3") {
		t.Fatalf("source metric repeated:\n%s", body)
	}
	if !strings.Contains(body, "other 1") {
		t.Fatal("a metric that is not repeated must stay")
	}
}

func TestMetricsUnknownOperationsStayOneLabel(t *testing.T) {
	k := metricsKernel()
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	for _, p := range []string{"/v1/nope/a", "/v1/nope/b", "/v1/echo/zzz", "/v1/x/y"} {
		do(t, "POST", srv.URL+p, "", `{}`)
	}
	_, body := do(t, "GET", srv.URL+"/metrics", "s3cret", "")
	if strings.Contains(body, `feature="nope"`) || strings.Contains(body, `op="zzz"`) || !strings.Contains(body, `feature="_unmatched"`) {
		t.Fatalf("cardinality:\n%s", body)
	}
}

func TestValidBuckets(t *testing.T) {
	if ValidBuckets([]float64{0.1, 1}) != nil || ValidBuckets(nil) == nil || ValidBuckets([]float64{1, 1}) == nil || ValidBuckets([]float64{-1}) == nil {
		t.Fatal("ValidBuckets")
	}
}

func TestMetricsServerOnlyServesMetrics(t *testing.T) {
	k := metricsKernel()
	srv := httptest.NewServer(k.MetricsHandler())
	defer srv.Close()
	if res, _ := do(t, "GET", srv.URL+"/metrics", "s3cret", ""); res.StatusCode != 200 {
		t.Fatalf("metrics: %d", res.StatusCode)
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/features", "s3cret", ""); res.StatusCode != 404 {
		t.Fatalf("the rest of the admin API must not be here: %d", res.StatusCode)
	}
	if res, _ := do(t, "GET", srv.URL+"/metrics", "", ""); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
}
