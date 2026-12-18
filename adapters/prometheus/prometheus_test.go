package prometheus

import (
	"bytes"
	"strings"
	"testing"

	prom "github.com/prometheus/client_golang/prometheus"
)

func TestRuntimeMetrics(t *testing.T) {
	var b bytes.Buffer
	New(Options{Runtime: true}).WritePrometheus(&b)
	for _, want := range []string{"# TYPE go_goroutines gauge", "go_memstats_alloc_bytes", "go_gc_duration_seconds"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestOffByDefaultAndCustomCollectors(t *testing.T) {
	s := New(Options{})
	var b bytes.Buffer
	s.WritePrometheus(&b)
	if b.Len() != 0 {
		t.Fatalf("an empty source writes nothing, got %q", b.String())
	}
	g := prom.NewGauge(prom.GaugeOpts{Name: "my_gauge", Help: "x"})
	s.Registry().MustRegister(g)
	g.Set(4)
	s.WritePrometheus(&b)
	if !strings.Contains(b.String(), "my_gauge 4") {
		t.Fatal(b.String())
	}
}

func TestConfigEnvAndValidate(t *testing.T) {
	var c Config
	env := map[string]string{"KERNEL_METRICS": "off", "KERNEL_METRICS_BUCKETS": "0.1, 0.5,2", "KERNEL_METRICS_PATH": "/-/m", "KERNEL_METRICS_RUNTIME": "false"}
	if err := c.ApplyEnv(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if c.On() || c.RuntimeOn() || c.Path != "/-/m" || len(c.Buckets) != 3 {
		t.Fatalf("%+v", c)
	}
	if !(Config{}).On() || !(Config{}).RuntimeOn() {
		t.Fatal("on by default")
	}
	for _, bad := range []Config{{Path: "metrics"}, {Buckets: []float64{1, 1}}, {Buckets: []float64{-1}}} {
		if bad.Validate() == nil {
			t.Errorf("%+v should be refused", bad)
		}
	}
	env = map[string]string{"KERNEL_METRICS": "maybe"}
	if (&Config{}).ApplyEnv(func(k string) string { return env[k] }) == nil {
		t.Fatal("want an error")
	}
}
