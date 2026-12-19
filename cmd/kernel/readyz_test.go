// cmd/kernel/readyz_test.go

package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
)

func readyz(t *testing.T, k *kernel.Kernel) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	k.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	return rec.Code, rec.Body.String()
}

// A kernel is ready while its features process answers, and not ready once that
// process is gone, so a load balancer sends the traffic to another instance.
func TestReadyzFollowsTheFeaturesProcess(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	k.AddReadinessCheck("features", s.checkReachable)

	if err := s.checkReachable(t.Context()); err == nil || !strings.Contains(err.Error(), "no features process") {
		t.Errorf("before any hello: %v", err)
	}
	stop := runProcess(t, kSock, filepath.Join(dir, "a.sock"), labelled{"svc", "v1"})
	ctx, cancel := t.Context(), func() {}
	defer cancel()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if code, body := readyz(t, k); code != http.StatusOK {
		t.Fatalf("with the process: %d %s", code, body)
	}
	stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body := readyz(t, k)
		if code == http.StatusServiceUnavailable && strings.Contains(body, "features") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the process stopped: %d %s", code, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	k.Drain()
	if code, body := readyz(t, k); code != http.StatusServiceUnavailable || !strings.Contains(body, "draining") {
		t.Errorf("draining: %d %s", code, body)
	}
}
