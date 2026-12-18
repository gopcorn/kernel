package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil/promlint"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/prometheus"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

type lintFeature struct{}

func (lintFeature) Name() string { return "echo" }
func (lintFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "say", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	return nil
}

// TestMetricsPassTheLinter scrapes a kernel with every source the binary can add
// and checks the output with the Prometheus linter (the checks promtool runs):
// valid text, one TYPE line per name, counters end in _total, no stray lines.
func TestMetricsPassTheLinter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := broker.NewBus(ctx, nil, broker.NewMemory(), broker.Options{})
	bus.Subscribe("t", func(context.Context, sdk.Event) error { return nil })
	bus.Publish(ctx, sdk.Event{Topic: "t"})
	time.Sleep(50 * time.Millisecond)

	k := kernel.New(
		kernel.WithAdminTokens(kernel.AdminToken{Name: "a", Token: "s3cret-token-0123456789", Scopes: []string{"*"}}),
		kernel.WithBuildInfo("v1.2.3", "abc"), kernel.WithCircuitBreaker(kernel.CircuitBreaker{}),
		kernel.WithMetrics(prometheus.New(prometheus.Options{Runtime: true}), bus),
	)
	if err := k.Use(lintFeature{}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	http.Post(srv.URL+"/v1/echo/say", "application/json", strings.NewReader("{}"))
	http.Post(srv.URL+"/v1/echo/nope", "application/json", strings.NewReader("{}"))

	req, _ := http.NewRequest("GET", srv.URL+"/metrics", nil)
	req.Header.Set("Authorization", "Bearer s3cret-token-0123456789")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	problems, err := promlint.New(bytes.NewReader(body)).Lint()
	if err != nil {
		t.Fatalf("not valid Prometheus text: %v\n%s", err, body)
	}
	for _, p := range problems {
		t.Errorf("%s: %s", p.Metric, p.Text)
	}
	for _, want := range []string{"go_goroutines", "kernel_requests_total", "kernel_events_published_total", "kernel_build_info", "kernel_feature_enabled"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %s", want)
		}
	}
}
